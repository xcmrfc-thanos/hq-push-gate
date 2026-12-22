package application

import (
	"context"
	"hash/fnv"
	"math/rand/v2"
	"sort"
	"strconv"
	"sync"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/services/quote-push/internal/domain"
)

// RouteIndex 路由索引接口（Redis 适配实现）：
// symgw:{market}:{symbol} -> 订阅该 symbol 的 gateway 集合；
// gwidslots:{gatewayId}  -> 该实例租约持有的槽位集合。
type RouteIndex interface {
	SymbolGateways(ctx context.Context, symKey string) ([]string, error)
	GatewaysOfSymbols(ctx context.Context, symKeys []string) (map[string][]string, error)
	GatewaySlots(ctx context.Context, gatewayID string) ([]uint32, error)
}

// Target 一个投递目标：实例与其持有的某个槽位。
type Target struct {
	GatewayID   string
	GatewaySlot uint32
}

// Router 将合并后的 tick 按订阅索引扇出到 ws_push 目标槽位。
// 同一 symbol 多实例订阅时每个实例投递一份；单实例多槽位按 symbol 稳定哈希选槽，
// 让一个实例持有的多个槽位/分区共同分担流量（避免全部灌到最小槽位形成热分区）。
type Router struct {
	idx       RouteIndex
	symCache  *routeCache[[]string]
	slotCache *routeCache[[]uint32]
}

func NewRouter(idx RouteIndex, ttl time.Duration) *Router {
	return &Router{
		idx:       idx,
		symCache:  newRouteCache[[]string](ttl),
		slotCache: newRouteCache[[]uint32](ttl),
	}
}

// Resolve 返回 symKey 的投递目标集合。
// 仅对缓存 miss 的 symbol 做一次批量查询；单个 symbol 查询失败降级跳过而不中断整批。
// 任一网关的槽位查询（Redis）失败时返回已解析的部分目标并向上透传错误，
// 由调用方（如 snapshot_kline 消费循环）触发重试，避免静默丢 K 线并提交 offset。
func (r *Router) Resolve(ctx context.Context, symKeys []string) (map[string][]Target, error) {
	gwBySym := make(map[string][]string, len(symKeys))
	misses := make([]string, 0, len(symKeys))
	seenMiss := make(map[string]struct{}, len(symKeys))
	for _, sym := range symKeys {
		if gws, ok := r.symCache.get(sym); ok {
			gwBySym[sym] = gws
			continue
		}
		if _, ok := seenMiss[sym]; ok {
			continue
		}
		seenMiss[sym] = struct{}{}
		misses = append(misses, sym)
	}
	if len(misses) > 0 {
		got, err := r.idx.GatewaysOfSymbols(ctx, misses)
		if err != nil && len(got) == 0 {
			return nil, err
		}
		for _, sym := range misses {
			gws, ok := got[sym]
			if !ok {
				continue // 单 symbol 查询失败：降级跳过，不中断整批
			}
			sorted := append([]string(nil), gws...)
			sort.Strings(sorted)
			r.symCache.set(sym, sorted)
			gwBySym[sym] = sorted
		}
	}

	out := make(map[string][]Target, len(symKeys))
	var firstErr error
	for _, sym := range symKeys {
		gws := gwBySym[sym]
		targets := make([]Target, 0, len(gws))
		for _, gw := range gws {
			slots, err := r.gatewaySlots(ctx, gw)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue // 继续解析其余网关，但最终向上透传错误
			}
			if len(slots) == 0 {
				continue // 实例暂未持有槽位（扩缩容中），跳过
			}
			targets = append(targets, Target{
				GatewayID:   gw,
				GatewaySlot: slots[slotForSymbol(sym, len(slots))],
			})
		}
		out[sym] = targets
	}
	if firstErr != nil {
		return out, firstErr
	}
	return out, nil
}

// Fanout 按 Resolve 结果将 ticks 分组为 slot -> ticks。
func (r *Router) Fanout(ticks []*hqv1.Tick, targets map[string][]Target) map[Target][]*hqv1.Tick {
	out := make(map[Target][]*hqv1.Tick)
	for _, t := range ticks {
		for _, tgt := range targets[domain.SymbolKey(t.Market, t.Symbol)] {
			out[tgt] = append(out[tgt], t)
		}
	}
	return out
}

// slotForSymbol 按 symbol 稳定哈希在实例槽位集合中选一个槽位（同 symbol 始终同槽，避免重复/乱序）。
func slotForSymbol(sym string, n int) int {
	if n <= 1 {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(sym))
	return int(h.Sum32() % uint32(n))
}

func (r *Router) gatewaySlots(ctx context.Context, gw string) ([]uint32, error) {
	if v, ok := r.slotCache.get(gw); ok {
		return v, nil
	}
	slots, err := r.idx.GatewaySlots(ctx, gw)
	if err != nil {
		return nil, err
	}
	sorted := append([]uint32(nil), slots...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	r.slotCache.set(gw, sorted)
	return sorted, nil
}

const routeCacheMaxEntries = 10000

// routeCache 短 TTL 缓存，吸收高频扇出下的 Redis 读放大。
// TTL 带 ±20% 随机抖动防止集体过期；条目数有上限并清理过期条目避免内存无界增长。
type routeCache[T any] struct {
	mu   sync.RWMutex
	ttl  time.Duration
	max  int
	data map[string]cacheEntry[T]
}

type cacheEntry[T any] struct {
	val     T
	expires time.Time
}

func newRouteCache[T any](ttl time.Duration) *routeCache[T] {
	return &routeCache[T]{ttl: ttl, max: routeCacheMaxEntries, data: make(map[string]cacheEntry[T])}
}

func (c *routeCache[T]) get(key string) (T, bool) {
	c.mu.RLock()
	e, ok := c.data[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.expires) {
		var zero T
		return zero, false
	}
	return e.val, true
}

func (c *routeCache[T]) set(key string, val T) {
	ttl := c.ttl
	if ttl > 0 {
		// ±20% 抖动：避免同一批 symbol 在扩容/发布后集体过期造成 Redis 尖峰
		ttl = time.Duration(float64(ttl) * (0.8 + rand.Float64()*0.4))
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.max > 0 && len(c.data) >= c.max {
		if _, exists := c.data[key]; !exists {
			for k, e := range c.data {
				if now.After(e.expires) {
					delete(c.data, k)
				}
			}
			if len(c.data) >= c.max {
				// 仍满：淘汰一个任意旧条目，保证有界
				for k := range c.data {
					delete(c.data, k)
					break
				}
			}
		}
	}
	c.data[key] = cacheEntry[T]{val: val, expires: now.Add(ttl)}
}

// toSlots 保留兼容辅助（旧 string 缓存转换）。
func toSlots(vals []string) []uint32 {
	out := make([]uint32, 0, len(vals))
	for _, v := range vals {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			out = append(out, uint32(n))
		}
	}
	return out
}

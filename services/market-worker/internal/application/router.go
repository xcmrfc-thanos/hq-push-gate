package application

import (
	"context"
	"hash/fnv"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/services/market-worker/internal/domain"
)

// RouteIndex 定义订阅路由索引查询端口（由 internal/infrastructure 实现）：
//   - symgw:{market}:{symbol} -> 订阅该标的的网关实例集合；
//   - gwidslots:{gatewayId}  -> 该实例租约持有的槽位集合。
type RouteIndex interface {
	GatewaysOfSymbols(ctx context.Context, symKeys []string) (map[string][]string, error)
	GatewaySlots(ctx context.Context, gatewayID string) ([]uint32, error)
}

// BatchGatewaySlotsIndex 可选批量网关槽位查询端口，用于 Pipeline 查询未命中缓存的 gwidslots:*。
type BatchGatewaySlotsIndex interface {
	GatewaySlotsBatch(ctx context.Context, gatewayIDs []string) (map[string][]uint32, error)
}

// Target 表示一条 ws_push 投递目标：网关实例与其持有的槽位编号。
type Target struct {
	GatewayID   string
	GatewaySlot uint32
}

// Router 将行情按订阅索引路由到目标网关槽位，并通过短 TTL 本地缓存吸收 Redis 读放大。
type Router struct {
	idx       RouteIndex
	symCache  *routeCache[[]string]
	slotCache *routeCache[[]uint32]
}

// NewRouter 创建带本地缓存 TTL 的行情路由器。
func NewRouter(idx RouteIndex, ttl time.Duration) *Router {
	return &Router{
		idx:       idx,
		symCache:  newRouteCache[[]string](ttl),
		slotCache: newRouteCache[[]uint32](ttl),
	}
}

// Resolve 批量解析标的集合对应的投递目标。
// 仅对缓存未命中的标的发起批量查询；任一网关槽位查询失败时返回已解析的部分结果并向上透传错误。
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
	var firstErr error
	if len(misses) > 0 {
		got, err := r.idx.GatewaysOfSymbols(ctx, misses)
		if err != nil {
			if len(got) == 0 {
				return nil, err
			}
			firstErr = err
		}
		for _, sym := range misses {
			gws, ok := got[sym]
			if !ok {
				continue
			}
			sorted := append([]string(nil), gws...)
			sort.Strings(sorted)
			r.symCache.set(sym, sorted)
			gwBySym[sym] = sorted
		}
	}

	slotsByGW := make(map[string][]uint32)
	gwMisses := make([]string, 0)
	seenGW := make(map[string]struct{})
	for _, sym := range symKeys {
		for _, gw := range gwBySym[sym] {
			if _, ok := seenGW[gw]; ok {
				continue
			}
			seenGW[gw] = struct{}{}
			if slots, ok := r.slotCache.get(gw); ok {
				slotsByGW[gw] = slots
			} else {
				gwMisses = append(gwMisses, gw)
			}
		}
	}
	if len(gwMisses) > 0 {
		if batchIdx, ok := r.idx.(BatchGatewaySlotsIndex); ok {
			got, err := batchIdx.GatewaySlotsBatch(ctx, gwMisses)
			if err != nil && firstErr == nil {
				firstErr = err
			}
			for gw, slots := range got {
				sorted := append([]uint32(nil), slots...)
				sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
				r.slotCache.set(gw, sorted)
				slotsByGW[gw] = sorted
			}
		} else {
			for _, gw := range gwMisses {
				slots, err := r.gatewaySlots(ctx, gw)
				if err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
				slotsByGW[gw] = slots
			}
		}
	}

	out := make(map[string][]Target, len(symKeys))
	for _, sym := range symKeys {
		gws := gwBySym[sym]
		targets := make([]Target, 0, len(gws))
		for _, gw := range gws {
			slots := slotsByGW[gw]
			if len(slots) == 0 {
				continue
			}
			targets = append(targets, Target{
				GatewayID:   gw,
				GatewaySlot: slots[slotForSymbol(sym, len(slots))],
			})
		}
		if len(targets) > 0 {
			out[sym] = targets
		}
	}
	if firstErr != nil {
		return out, firstErr
	}
	return out, nil
}

// Fanout 按解析好的目标映射将行情切片按 (GatewayID, GatewaySlot) 分组聚合。
func (r *Router) Fanout(ticks []*hqv1.Tick, targets map[string][]Target) map[Target][]*hqv1.Tick {
	out := make(map[Target][]*hqv1.Tick)
	for _, t := range ticks {
		for _, tgt := range targets[domain.SymbolKey(t.Market, t.Symbol)] {
			out[tgt] = append(out[tgt], t)
		}
	}
	return out
}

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

const (
	routeCacheMaxEntries  = 10000
	routeCacheEvictSample = 32
)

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
		ttl = time.Duration(float64(ttl) * (0.8 + rand.Float64()*0.4))
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.max > 0 && len(c.data) >= c.max {
		if _, exists := c.data[key]; !exists {
			checked := 0
			var oldestKey string
			var oldestExp time.Time
			for k, e := range c.data {
				if now.After(e.expires) {
					delete(c.data, k)
				} else if oldestKey == "" || e.expires.Before(oldestExp) {
					oldestKey = k
					oldestExp = e.expires
				}
				checked++
				if checked >= routeCacheEvictSample {
					break
				}
			}
			if len(c.data) >= c.max && oldestKey != "" {
				delete(c.data, oldestKey)
			}
		}
	}
	c.data[key] = cacheEntry[T]{val: val, expires: now.Add(ttl)}
}

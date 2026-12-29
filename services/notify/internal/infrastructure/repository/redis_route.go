package repository

import (
	"context"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/resilience"
)

const gatewaySlotsCacheTTL = time.Second

type cachedGatewaySlots struct {
	slots   []uint32
	expires time.Time
}

// RedisRoute 基于 Redis 的在线用户投递路由索引：
// conn:{userId} -> gatewayId；gwidslots:{gatewayId} -> 槽位集合（带 1s 本地缓存）。
type RedisRoute struct {
	r         *redis.Client
	exec      *resilience.Executor
	mu        sync.RWMutex
	slotCache map[string]cachedGatewaySlots
}

// NewRedisRoute 创建 Redis 路由索引适配器。
func NewRedisRoute(r *redis.Client) *RedisRoute {
	return &RedisRoute{
		r:         r,
		slotCache: make(map[string]cachedGatewaySlots),
	}
}

// WithBreaker 注入 Redis 熔断器并封装为 resilience.Executor。
func (s *RedisRoute) WithBreaker(b *resilience.Breaker) *RedisRoute {
	if b != nil {
		s.exec = resilience.NewExecutor(0, b)
	}
	return s
}

// GatewayOfUser 查询用户当前连接的网关实例 ID；不在线时返回空串。
func (s *RedisRoute) GatewayOfUser(ctx context.Context, userID string) (string, error) {
	var v string
	err := s.exec.DoSync(ctx, func(cctx context.Context) error {
		var e error
		v, e = s.r.Get(cctx, contract.RedisConnPrefix+userID).Result()
		if e == redis.Nil {
			v = ""
			return nil
		}
		return e
	})
	return v, err
}

// SlotsOfGateway 查询指定网关实例当前租约持有的槽位列表（带 1s 本地缓存以吸收高频告警路由读放大）。
func (s *RedisRoute) SlotsOfGateway(ctx context.Context, gatewayID string) ([]uint32, error) {
	now := time.Now()
	s.mu.RLock()
	if s.slotCache != nil {
		if entry, ok := s.slotCache[gatewayID]; ok && now.Before(entry.expires) {
			s.mu.RUnlock()
			return entry.slots, nil
		}
	}
	s.mu.RUnlock()

	var vals []string
	if err := s.exec.DoSync(ctx, func(cctx context.Context) error {
		var e error
		vals, e = s.r.SMembers(cctx, contract.RedisGwSlotsPfx+gatewayID).Result()
		return e
	}); err != nil {
		return nil, err
	}
	out := make([]uint32, 0, len(vals))
	for _, v := range vals {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			out = append(out, uint32(n))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })

	s.mu.Lock()
	if s.slotCache == nil {
		s.slotCache = make(map[string]cachedGatewaySlots)
	}
	s.slotCache[gatewayID] = cachedGatewaySlots{slots: out, expires: time.Now().Add(gatewaySlotsCacheTTL)}
	s.mu.Unlock()
	return out, nil
}

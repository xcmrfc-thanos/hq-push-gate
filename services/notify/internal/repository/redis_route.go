package repository

import (
	"context"
	"strconv"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/resilience"
)

// RedisRoute 告警投递路由索引：
// conn:{userId} -> gatewayId（在线实例）；
// gwidslots:{gatewayId} -> 该实例租约持有的槽位集合。
type RedisRoute struct {
	r       *redis.Client
	breaker *resilience.Breaker
}

func NewRedisRoute(r *redis.Client) *RedisRoute { return &RedisRoute{r: r} }

// WithBreaker 注入 Redis 调用熔断/超时保护（docs/13 §三）。
func (s *RedisRoute) WithBreaker(b *resilience.Breaker) *RedisRoute {
	s.breaker = b
	return s
}

func (s *RedisRoute) do(ctx context.Context, fn func(context.Context) error) error {
	if s.breaker == nil {
		return fn(ctx)
	}
	return s.breaker.Do(ctx, fn)
}

// GatewayOfUser 用户当前连接所在实例；空串表示不在线。
func (s *RedisRoute) GatewayOfUser(ctx context.Context, userID string) (string, error) {
	var v string
	err := s.do(ctx, func(cctx context.Context) error {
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

// SlotsOfGateway 实例持有的槽位（无槽位视为不可路由）。
func (s *RedisRoute) SlotsOfGateway(ctx context.Context, gatewayID string) ([]uint32, error) {
	var vals []string
	if err := s.do(ctx, func(cctx context.Context) error {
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
	return out, nil
}

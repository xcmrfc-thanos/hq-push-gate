package repository

import (
	"context"
	"strconv"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/resilience"
)

// RedisRoute 基于 Redis 的在线用户投递路由索引：
// conn:{userId} -> gatewayId；gwidslots:{gatewayId} -> 槽位集合。
type RedisRoute struct {
	r    *redis.Client
	exec *resilience.Executor
}

// NewRedisRoute 创建 Redis 路由索引适配器。
func NewRedisRoute(r *redis.Client) *RedisRoute { return &RedisRoute{r: r} }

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
	err := s.exec.Do(ctx, func(cctx context.Context) error {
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

// SlotsOfGateway 查询指定网关实例当前租约持有的槽位列表。
func (s *RedisRoute) SlotsOfGateway(ctx context.Context, gatewayID string) ([]uint32, error) {
	var vals []string
	if err := s.exec.Do(ctx, func(cctx context.Context) error {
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

package application

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/resilience"
)

const (
	// touchBatchSize 单次 Redis Pipeline 批大小：心跳续期按 500 条拆分，避免超大 Pipeline 阻塞 Redis。
	touchBatchSize = 500
	// connKeyTTL 建连写入 conn:{uid} 的 TTL（覆盖 20s 分片轮换心跳续期周期，留足 3x 余量）。
	connKeyTTL = 60 * time.Second
	// subIndexCallTimeout 未注入熔断器时的单次 Redis 调用超时。
	subIndexCallTimeout = 2 * time.Second
)

// removeConnScript 原子删除 conn:{uid}：仅当值仍指向本实例 gateway_id 时才 DEL，
// 避免并发场景下误删用户在其他网关实例上的新连接映射。
var removeConnScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

// SubIndex 基于 Redis 的订阅与在线路由聚合索引：
//   - symgw:{market}:{symbol} <- gatewayId 集合（供 quote-push 路由）；
//   - gwsubs:{gatewayId}      <- market:symbol 集合（实例订阅摘要）；
//   - conn:{userId}           <- gatewayId（TTL 心跳×3，供 notify 路由告警）。
type SubIndex struct {
	r         *redis.Client
	gatewayID string
	ttl       time.Duration
	exec      *resilience.Executor
}

// NewSubIndex 创建带默认 2s 调用超时保护的订阅索引适配器。
func NewSubIndex(r *redis.Client, gatewayID string, ttl time.Duration) *SubIndex {
	return &SubIndex{
		r:         r,
		gatewayID: gatewayID,
		ttl:       ttl,
		exec:      resilience.NewExecutor(subIndexCallTimeout, nil),
	}
}

// WithBreaker 注入共享 Redis 熔断器（nil 恢复为默认 2s 超时执行器）。
func (s *SubIndex) WithBreaker(b *resilience.Breaker) *SubIndex {
	if b != nil {
		s.exec = resilience.NewExecutor(0, b)
	} else {
		s.exec = resilience.NewExecutor(subIndexCallTimeout, nil)
	}
	return s
}

// MarkConn 建连后立即写入 conn:{uid} -> gatewayId，消除首次心跳前的告警路由盲窗。
func (s *SubIndex) MarkConn(ctx context.Context, userID string) error {
	return s.exec.DoSync(ctx, func(cctx context.Context) error {
		return s.r.Set(cctx, contract.RedisConnPrefix+userID, s.gatewayID, connKeyTTL).Err()
	})
}

// RemoveConn 用户最后一条连接断开时以 Lua 脚本原子清理 conn:{uid}（仅当仍指向本实例才删除）。
func (s *SubIndex) RemoveConn(ctx context.Context, userID string) error {
	key := contract.RedisConnPrefix + userID
	return s.exec.DoSync(ctx, func(cctx context.Context) error {
		return removeConnScript.Run(cctx, s.r, []string{key}, s.gatewayID).Err()
	})
}

// Subscribe 幂等登记本实例对指定 symbol 集合的订阅需求。
func (s *SubIndex) Subscribe(ctx context.Context, symKeys ...string) error {
	if len(symKeys) == 0 {
		return nil
	}
	return s.exec.DoSync(ctx, func(cctx context.Context) error {
		pipe := s.r.Pipeline()
		for _, k := range symKeys {
			pipe.SAdd(cctx, contract.RedisSymGwPrefix+k, s.gatewayID)
			pipe.Expire(cctx, contract.RedisSymGwPrefix+k, s.ttl)
			pipe.SAdd(cctx, contract.RedisGwSubsPrefix+s.gatewayID, k)
		}
		pipe.Expire(cctx, contract.RedisGwSubsPrefix+s.gatewayID, s.ttl)
		_, err := pipe.Exec(cctx)
		return err
	})
}

// Unsubscribe 移除本实例对指定 symbol 集合的订阅登记（由调用方保证本实例引用计数归零）。
func (s *SubIndex) Unsubscribe(ctx context.Context, symKeys ...string) error {
	if len(symKeys) == 0 {
		return nil
	}
	return s.exec.DoSync(ctx, func(cctx context.Context) error {
		pipe := s.r.Pipeline()
		for _, k := range symKeys {
			pipe.SRem(cctx, contract.RedisGwSubsPrefix+s.gatewayID, k)
			pipe.SRem(cctx, contract.RedisSymGwPrefix+k, s.gatewayID)
		}
		_, err := pipe.Exec(cctx)
		return err
	})
}

// Touch 心跳续期 conn:{uid} 与活跃订阅索引 TTL（每批 500 条拆分 Pipeline，避免管道风暴）。
func (s *SubIndex) Touch(ctx context.Context, userIDs []string, symKeys []string) error {
	var firstErr error
	for start := 0; start < len(userIDs); start += touchBatchSize {
		end := start + touchBatchSize
		if end > len(userIDs) {
			end = len(userIDs)
		}
		batch := userIDs[start:end]
		err := s.exec.DoSync(ctx, func(cctx context.Context) error {
			pipe := s.r.Pipeline()
			for _, uid := range batch {
				pipe.Set(cctx, contract.RedisConnPrefix+uid, s.gatewayID, connKeyTTL)
			}
			_, e := pipe.Exec(cctx)
			return e
		})
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if len(symKeys) > 0 {
		gwSubsKey := contract.RedisGwSubsPrefix + s.gatewayID
		for start := 0; start < len(symKeys); start += touchBatchSize {
			end := start + touchBatchSize
			if end > len(symKeys) {
				end = len(symKeys)
			}
			chunk := symKeys[start:end]
			err := s.exec.DoSync(ctx, func(cctx context.Context) error {
				pipe := s.r.Pipeline()
				for _, k := range chunk {
					pipe.SAdd(cctx, contract.RedisSymGwPrefix+k, s.gatewayID)
					pipe.Expire(cctx, contract.RedisSymGwPrefix+k, s.ttl)
				}
				members := make([]any, len(chunk))
				for i, k := range chunk {
					members[i] = k
				}
				pipe.SAdd(cctx, gwSubsKey, members...)
				pipe.Expire(cctx, gwSubsKey, s.ttl)
				_, e := pipe.Exec(cctx)
				return e
			})
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

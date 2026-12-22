package application

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
)

const (
	// touchBatchSize 单次 Redis Pipeline 的命令/键批大小：20 万在线用户心跳按 500 分批，
	// 避免单条超大 Pipeline 阻塞 Redis 事件循环（管道风暴）。
	touchBatchSize = 500
	// connKeyTTL 建连即写 conn:{uid} 的 TTL（与心跳续期一致，消除前 0–5s 告警盲窗）。
	connKeyTTL = 30 * time.Second
)

// SubIndex 订阅聚合索引（Redis 适配）：
// symgw:{market}:{symbol} <- gatewayId 集合（quote-push 路由用）
// gwsubs:{gatewayId}      <- market:symbol 集合（实例订阅摘要）
// conn:{userId}           <- gatewayId（TTL 心跳×3）
type SubIndex struct {
	r         *redis.Client
	gatewayID string
	ttl       time.Duration
}

func NewSubIndex(r *redis.Client, gatewayID string, ttl time.Duration) *SubIndex {
	return &SubIndex{r: r, gatewayID: gatewayID, ttl: ttl}
}

// MarkConn 建连成功注册 Hub 后立即写入 conn:{uid} -> gatewayId（异步调用由接入层负责），
// 消除心跳周期前 0–5s 的告警路由盲窗。
func (s *SubIndex) MarkConn(ctx context.Context, userID string) error {
	return s.r.Set(ctx, contract.RedisConnPrefix+userID, s.gatewayID, connKeyTTL).Err()
}

// Subscribe 登记本实例对该 symbol 的需要（幂等）。
func (s *SubIndex) Subscribe(ctx context.Context, symKeys ...string) error {
	pipe := s.r.Pipeline()
	for _, k := range symKeys {
		pipe.SAdd(ctx, contract.RedisSymGwPrefix+k, s.gatewayID)
		pipe.Expire(ctx, contract.RedisSymGwPrefix+k, s.ttl)
		pipe.SAdd(ctx, contract.RedisGwSubsPrefix+s.gatewayID, k)
	}
	pipe.Expire(ctx, contract.RedisGwSubsPrefix+s.gatewayID, s.ttl)
	_, err := pipe.Exec(ctx)
	return err
}

// Unsubscribe 移除本实例对该 symbol 的需要；
// symgw 集合只有在本实例不再需要时才移除实例成员。
func (s *SubIndex) Unsubscribe(ctx context.Context, symKeys ...string) error {
	pipe := s.r.Pipeline()
	for _, k := range symKeys {
		pipe.SRem(ctx, contract.RedisGwSubsPrefix+s.gatewayID, k)
		pipe.SRem(ctx, contract.RedisSymGwPrefix+k, s.gatewayID)
	}
	_, err := pipe.Exec(ctx)
	return err
}

// Touch 心跳续期：conn:{userId} 与订阅摘要 TTL。
// 每批 500 条拆分独立 Pipeline 发送，杜绝单次 20 万命令打爆 Redis。
func (s *SubIndex) Touch(ctx context.Context, userIDs []string, symKeys []string) error {
	var firstErr error
	for start := 0; start < len(userIDs); start += touchBatchSize {
		end := start + touchBatchSize
		if end > len(userIDs) {
			end = len(userIDs)
		}
		pipe := s.r.Pipeline()
		for _, uid := range userIDs[start:end] {
			pipe.Set(ctx, contract.RedisConnPrefix+uid, s.gatewayID, connKeyTTL)
		}
		if _, err := pipe.Exec(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if len(symKeys) > 0 {
		for start := 0; start < len(symKeys); start += touchBatchSize {
			end := start + touchBatchSize
			if end > len(symKeys) {
				end = len(symKeys)
			}
			pipe := s.r.Pipeline()
			if start == 0 {
				pipe.Expire(ctx, contract.RedisGwSubsPrefix+s.gatewayID, s.ttl)
			}
			for _, k := range symKeys[start:end] {
				// 活跃 symbol 自愈：索引键过期丢失后由心跳重新登记并续期
				pipe.SAdd(ctx, contract.RedisSymGwPrefix+k, s.gatewayID)
				pipe.Expire(ctx, contract.RedisSymGwPrefix+k, s.ttl)
			}
			if _, err := pipe.Exec(ctx); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

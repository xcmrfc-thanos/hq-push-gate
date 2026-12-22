package repository

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/ws-gateway/internal/application"
)

// offsetTTL 略小于 ws_push 1h 保留期，避免 offset 比消息活得久导致重启后指向已过期 offset。
const offsetTTL = 50 * time.Minute

// ErrLeaseNotHeld 提交 offset 时槽位租约不再属于本实例（fencing 校验失败）。
var ErrLeaseNotHeld = errors.New("slot lease not held by this gateway/fencing token")

// setOffsetFencedScript 仅当 gwslease:{slot} 的 gateway_id 与 fencing_token 均匹配时写 offset。
// KEYS[1]=gwslease:{slot}, KEYS[2]=offset:ws_push:{slot}
// ARGV: gateway_id, fencing_token, offset, ttl_ms
var setOffsetFencedScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[1])
if cur == false then
  return 0
end
local rec = cjson.decode(cur)
if rec["gateway_id"] ~= ARGV[1] or rec["fencing_token"] ~= tonumber(ARGV[2]) then
  return 0
end
redis.call('SET', KEYS[2], ARGV[3], 'PX', tonumber(ARGV[4]))
return 1
`)

// OffsetStore ws_push 分区 offset 的 Redis 存取（key: offset:ws_push:{slot}）。
type OffsetStore struct {
	r       *redis.Client
	breaker *resilience.Breaker
}

func NewOffsetStore(r *redis.Client) *OffsetStore { return &OffsetStore{r: r} }

// WithBreaker 注入 Redis 调用熔断/超时保护（docs/13 §三）。
func (s *OffsetStore) WithBreaker(b *resilience.Breaker) *OffsetStore {
	s.breaker = b
	return s
}

func (s *OffsetStore) do(ctx context.Context, fn func(context.Context) error) error {
	if s.breaker == nil {
		return fn(ctx)
	}
	return s.breaker.Do(ctx, fn)
}

func offsetKey(slot uint32) string {
	return contract.RedisWsPushOffset + ":" + strconv.FormatUint(uint64(slot), 10)
}

func (s *OffsetStore) GetSlotOffset(ctx context.Context, slot uint32) (int64, bool, error) {
	var v string
	err := s.do(ctx, func(cctx context.Context) error {
		var e error
		v, e = s.r.Get(cctx, offsetKey(slot)).Result()
		if e == redis.Nil {
			v = ""
			return nil
		}
		return e
	})
	if err != nil || v == "" {
		return 0, false, err
	}
	off, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, false, nil
	}
	return off, true, nil
}

func (s *OffsetStore) SetSlotOffset(ctx context.Context, slot uint32, offset int64) error {
	return s.do(ctx, func(cctx context.Context) error {
		return s.r.Set(cctx, offsetKey(slot), offset, offsetTTL).Err()
	})
}

// SetSlotOffsetFenced 带 fencing 校验的 offset 提交：仅当槽位租约仍属于
// (gatewayID, fencing) 时写入，防止失租旧实例覆盖继任者进度。
func (s *OffsetStore) SetSlotOffsetFenced(ctx context.Context, slot uint32, gatewayID string, fencing int64, offset int64) error {
	leaseKey := contract.RedisSlotLeasePfx + strconv.FormatUint(uint64(slot), 10)
	// 熔断器只包裹真实 Redis 调用：业务失租（脚本返回 0）不是依赖故障，
	// 必须在 breaker 之外判定，避免连续失租误触发共享 ws_gateway_redis 熔断器。
	var res int
	err := s.do(ctx, func(cctx context.Context) error {
		var e error
		res, e = setOffsetFencedScript.Run(cctx, s.r, []string{leaseKey, offsetKey(slot)},
			gatewayID, strconv.FormatInt(fencing, 10), offset, offsetTTL.Milliseconds()).Int()
		return e
	})
	if err != nil {
		return err
	}
	if res != 1 {
		return ErrLeaseNotHeld
	}
	return nil
}

var _ application.RedisOffsetStore = (*OffsetStore)(nil)

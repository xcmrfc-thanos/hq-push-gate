// Package infrastructure 提供 ws-gateway 外部依赖适配器：Redis 槽位 offset、一次性票据、VIP 权益缓存与内部权益回源客户端。
package infrastructure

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

const (
	// offsetTTL 略小于 ws_push 1h 保留期，避免重启后指向已过期 offset。
	offsetTTL = 50 * time.Minute
	// offsetCallTimeout 未注入熔断器时的单次 Redis 调用超时。
	offsetCallTimeout = 2 * time.Second
)

// ErrLeaseNotHeld 提交 offset 时槽位租约不再属于本实例（fencing 校验失败）。
var ErrLeaseNotHeld = errors.New("slot lease not held by this gateway/fencing token")

// setOffsetFencedScript 仅当 gwslease:{slot} 的 gateway_id 与 fencing_token 均匹配时写入 offset。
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

// OffsetStore 基于 Redis 的 ws_push 分区 offset 存取适配器（key: offset:ws_push:{slot}）。
type OffsetStore struct {
	r    *redis.Client
	exec *resilience.Executor
}

// NewOffsetStore 创建默认带 2s 超时保护的分区 offset 存储适配器。
func NewOffsetStore(r *redis.Client) *OffsetStore {
	return &OffsetStore{
		r:    r,
		exec: resilience.NewExecutor(offsetCallTimeout, nil),
	}
}

// WithBreaker 注入共享 Redis 熔断器（见 docs/architecture/07-adr.md）。
func (s *OffsetStore) WithBreaker(b *resilience.Breaker) *OffsetStore {
	if b != nil {
		s.exec = resilience.NewExecutor(0, b)
	} else {
		s.exec = resilience.NewExecutor(offsetCallTimeout, nil)
	}
	return s
}

func offsetKey(slot uint32) string {
	return contract.RedisWsPushOffset + ":" + strconv.FormatUint(uint64(slot), 10)
}

// GetSlotOffset 读取指定槽位已提交的消费 offset。
func (s *OffsetStore) GetSlotOffset(ctx context.Context, slot uint32) (int64, bool, error) {
	var v string
	err := s.exec.DoSync(ctx, func(cctx context.Context) error {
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

// SetSlotOffset 直接写入指定槽位 offset（无 fencing 校验，仅限管理/测试用途）。
func (s *OffsetStore) SetSlotOffset(ctx context.Context, slot uint32, offset int64) error {
	return s.exec.DoSync(ctx, func(cctx context.Context) error {
		return s.r.Set(cctx, offsetKey(slot), offset, offsetTTL).Err()
	})
}

// SetSlotOffsetFenced 带 fencing 校验原子提交 offset；业务失租返回 ErrLeaseNotHeld 且不计入熔断失败。
func (s *OffsetStore) SetSlotOffsetFenced(ctx context.Context, slot uint32, gatewayID string, fencing int64, offset int64) error {
	leaseKey := contract.RedisSlotLeasePfx + strconv.FormatUint(uint64(slot), 10)
	var res int
	err := s.exec.DoSync(ctx, func(cctx context.Context) error {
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

package repository

import (
	"context"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/ws-gateway/internal/application"
)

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

func (s *OffsetStore) GetSlotOffset(ctx context.Context, slot uint32) (int64, bool, error) {
	var v string
	err := s.do(ctx, func(cctx context.Context) error {
		var e error
		v, e = s.r.Get(cctx, contract.RedisWsPushOffset+":"+strconv.FormatUint(uint64(slot), 10)).Result()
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
	// ws_push 保留 1h，offset 记录保留 2h 即可
	return s.do(ctx, func(cctx context.Context) error {
		return s.r.Set(cctx, contract.RedisWsPushOffset+":"+strconv.FormatUint(uint64(slot), 10),
			offset, 2*time.Hour).Err()
	})
}

var _ application.RedisOffsetStore = (*OffsetStore)(nil)

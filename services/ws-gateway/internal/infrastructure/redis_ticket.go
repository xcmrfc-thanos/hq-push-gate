package infrastructure

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/resilience"
)

const ticketCallTimeout = 2 * time.Second

// RedisTicketStore 一次性开发者 WS 票据的 Redis 适配器（键 open:ws:{ticket} -> uid，60s TTL）。
// Peek 非破坏性读取，Take 通过 GETDEL 原子取后即焚。
type RedisTicketStore struct {
	rdb  *redis.Client
	exec *resilience.Executor
}

// NewRedisTicketStore 创建默认带 2s 超时保护的 Redis 票据存储。
func NewRedisTicketStore(rdb *redis.Client) *RedisTicketStore {
	return &RedisTicketStore{
		rdb:  rdb,
		exec: resilience.NewExecutor(ticketCallTimeout, nil),
	}
}

// WithBreaker 注入共享 Redis 熔断器（单层 resilience.Executor 保护，避免双层超时嵌套）。
func (s *RedisTicketStore) WithBreaker(b *resilience.Breaker) *RedisTicketStore {
	if b != nil {
		s.exec = resilience.NewExecutor(0, b)
	} else {
		s.exec = resilience.NewExecutor(ticketCallTimeout, nil)
	}
	return s
}

// Take 通过 Redis GETDEL 原子读取并销毁一次性票据。
func (s *RedisTicketStore) Take(ctx context.Context, ticket string) (string, bool) {
	var v string
	err := s.exec.DoSync(ctx, func(cctx context.Context) error {
		var e error
		v, e = s.rdb.GetDel(cctx, "open:ws:"+ticket).Result()
		if e == redis.Nil {
			return nil
		}
		return e
	})
	if err != nil || v == "" {
		return "", false
	}
	return v, true
}

// Peek 非破坏性读取票据对应的 uid（不消耗票据），供接入层在 Origin 校验与名额预占通过后再执行 Take。
func (s *RedisTicketStore) Peek(ctx context.Context, ticket string) (string, bool) {
	var v string
	err := s.exec.DoSync(ctx, func(cctx context.Context) error {
		var e error
		v, e = s.rdb.Get(cctx, "open:ws:"+ticket).Result()
		if e == redis.Nil {
			return nil
		}
		return e
	})
	if err != nil || v == "" {
		return "", false
	}
	return v, true
}

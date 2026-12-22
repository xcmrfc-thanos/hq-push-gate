// Redis 票据存取：open:ws:{ticket} → uid（biz /open/v1/ws-ticket 签发，60s TTL）。
// Take 用 GETDEL 原子命令（Redis 6.2+）取后即焚，杜绝并发两次请求同时拿到同一 ticket。
package repository

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/resilience"
)

// RedisTicketStore TicketStore 的 Redis 实现（取后即焚，一次性票据）。
type RedisTicketStore struct {
	rdb     *redis.Client
	breaker *resilience.Breaker
}

func NewRedisTicketStore(rdb *redis.Client) *RedisTicketStore { return &RedisTicketStore{rdb: rdb} }

// WithBreaker 注入 Redis 调用熔断/超时保护（docs/13 §三）。
func (s *RedisTicketStore) WithBreaker(b *resilience.Breaker) *RedisTicketStore {
	s.breaker = b
	return s
}

func (s *RedisTicketStore) Take(ctx context.Context, ticket string) (string, bool) {
	// GETDEL 原子取删（Redis 6.2+）：GET+DEL 两步非原子，并发时两个请求都能 GET 到同一 ticket
	var v string
	err := resilience.Call(ctx, 2*time.Second, func(cctx context.Context) error {
		if s.breaker != nil {
			return s.breaker.Do(cctx, func(cc context.Context) error {
				var e error
				v, e = s.rdb.GetDel(cc, "open:ws:"+ticket).Result()
				if e == redis.Nil {
					return nil
				}
				return e
			})
		}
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

// Peek 非破坏性读取票据对应的 uid（不删除），供接入层在 Origin 校验与
// 单用户连接名额预占通过后再执行 Take（GETDEL），避免 403/429 误烧一次性票据。
func (s *RedisTicketStore) Peek(ctx context.Context, ticket string) (string, bool) {
	var v string
	err := resilience.Call(ctx, 2*time.Second, func(cctx context.Context) error {
		if s.breaker != nil {
			return s.breaker.Do(cctx, func(cc context.Context) error {
				var e error
				v, e = s.rdb.Get(cc, "open:ws:"+ticket).Result()
				if e == redis.Nil {
					return nil
				}
				return e
			})
		}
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

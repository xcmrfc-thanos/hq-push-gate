// Redis 票据存取：open:ws:{ticket} → uid（biz /open/v1/ws-ticket 签发，60s TTL）。
// Take 用 GETDEL 原子命令（Redis 6.2+）取后即焚，杜绝并发两次请求同时拿到同一 ticket。
package repository

import (
	"context"
	"strconv"

	"github.com/redis/go-redis/v9"
)

// RedisTicketStore TicketStore 的 Redis 实现（取后即焚，一次性票据）。
type RedisTicketStore struct{ rdb *redis.Client }

func NewRedisTicketStore(rdb *redis.Client) *RedisTicketStore { return &RedisTicketStore{rdb: rdb} }

func (s *RedisTicketStore) Take(ctx context.Context, ticket string) (int64, bool) {
	// GETDEL 原子取删（Redis 6.2+）：GET+DEL 两步非原子，并发时两个请求都能 GET 到同一 ticket
	v, err := s.rdb.GetDel(ctx, "open:ws:"+ticket).Result()
	if err != nil || v == "" {
		return 0, false
	}
	uid, err := strconv.ParseInt(v, 10, 64)
	if err != nil || uid <= 0 {
		return 0, false
	}
	return uid, true
}

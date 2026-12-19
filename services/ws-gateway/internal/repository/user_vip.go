// Redis user_vip 权益缓存读（B22，ADR-040：复核走 Redis 免打库）。
// 键 `user_vip:{id}` 由 biz-service 写路径维护（grant/expireOverdue 同步，TTL 5min）；
// 值格式 `planType|expireEpochSec`（expire 为空或 0 = 无期限；expire 已过按 free）。
package repository

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/resilience"
)

// UserVipPrefix user_vip 缓存键前缀（与 biz-service VipCache 一致）。
const UserVipPrefix = "user_vip:"

// UserVipStore 权益读取（复核器/建连用）。
type UserVipStore interface {
	// PlanType 返回用户套餐（free|vip1|vip2|vip3）；无缓存/格式非法返回 ("", false)。
	PlanType(ctx context.Context, uid string) (string, bool)
}

// RedisUserVipStore UserVipStore 的 Redis 实现。
type RedisUserVipStore struct {
	rdb     *redis.Client
	breaker *resilience.Breaker
}

func NewRedisUserVipStore(rdb *redis.Client) *RedisUserVipStore { return &RedisUserVipStore{rdb: rdb} }

// WithBreaker 注入 Redis 调用熔断/超时保护（docs/13 §三）。
func (s *RedisUserVipStore) WithBreaker(b *resilience.Breaker) *RedisUserVipStore {
	s.breaker = b
	return s
}

func (s *RedisUserVipStore) PlanType(ctx context.Context, uid string) (string, bool) {
	var v string
	err := resilience.Call(ctx, 2*time.Second, func(cctx context.Context) error {
		if s.breaker != nil {
			return s.breaker.Do(cctx, func(cc context.Context) error {
				var e error
				v, e = s.rdb.Get(cc, UserVipPrefix+uid).Result()
				if e == redis.Nil {
					return nil
				}
				return e
			})
		}
		var e error
		v, e = s.rdb.Get(cctx, UserVipPrefix+uid).Result()
		if e == redis.Nil {
			return nil
		}
		return e
	})
	if err != nil || v == "" {
		return "", false
	}
	planType, expireSec, ok := ParseUserVipValue(v)
	if !ok {
		return "", false
	}
	// 缓存值中的到期时间已过 → 按 free（与 biz-service VipCache 一致；到期降级 job 前的窗口期兜底）
	if expireSec > 0 && time.Unix(expireSec, 0).Before(time.Now()) {
		return "free", true
	}
	return planType, true
}

// ParseUserVipValue 解析 `planType|expireEpochSec`（expire 段可为空）。
func ParseUserVipValue(v string) (planType string, expireSec int64, ok bool) {
	bar := strings.IndexByte(v, '|')
	pt := v
	if bar >= 0 {
		pt = v[:bar]
		exp := v[bar+1:]
		if exp != "" {
			n, err := strconv.ParseInt(exp, 10, 64)
			if err != nil {
				return "", 0, false
			}
			expireSec = n
		}
	}
	if pt == "" {
		return "", 0, false
	}
	return pt, expireSec, true
}

// Redis user_vip 权益缓存读（B22，ADR-040：复核走 Redis 免打库）。
// 键 `user_vip:{id}` 由 biz-service 写路径维护（grant/expireOverdue 同步，TTL 24h）；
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

const (
	// userVipBatchSize MGET 批大小：复核器一次复核大批在线用户时按 500 键拆分。
	userVipBatchSize = 500
	// userVipCallTimeout 无熔断器时的单次调用超时。
	userVipCallTimeout = 2 * time.Second
)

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

// withGuard 单层熔断/超时包装：Breaker.Do 自身已含 resilience.Call，避免双层嵌套。
func (s *RedisUserVipStore) withGuard(ctx context.Context, fn func(context.Context) error) error {
	if s.breaker != nil {
		return s.breaker.Do(ctx, fn)
	}
	return resilience.Call(ctx, userVipCallTimeout, fn)
}

func (s *RedisUserVipStore) PlanType(ctx context.Context, uid string) (string, bool) {
	var v string
	err := s.withGuard(ctx, func(cctx context.Context) error {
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
	return resolveUserVipPlan(v, time.Now())
}

// PlanTypesBatch 批量查询用户套餐（MGET 每批 500 键）；返回 map[uid]planType。
// 无缓存/格式非法的用户不出现在结果 map 中；缓存 expire 已过解析为 "free"。
func (s *RedisUserVipStore) PlanTypesBatch(ctx context.Context, userIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	var firstErr error
	for start := 0; start < len(userIDs); start += userVipBatchSize {
		if err := ctx.Err(); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			break
		}
		end := start + userVipBatchSize
		if end > len(userIDs) {
			end = len(userIDs)
		}
		chunk := userIDs[start:end]
		keys := make([]string, len(chunk))
		for i, uid := range chunk {
			keys[i] = UserVipPrefix + uid
		}
		var vals []any
		err := s.withGuard(ctx, func(cctx context.Context) error {
			var e error
			vals, e = s.rdb.MGet(cctx, keys...).Result()
			return e
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		now := time.Now()
		for i, raw := range vals {
			if i >= len(chunk) {
				break
			}
			str, ok := raw.(string)
			if !ok || str == "" {
				continue
			}
			if pt, ok := resolveUserVipPlan(str, now); ok {
				out[chunk[i]] = pt
			}
		}
	}
	return out, firstErr
}

// resolveUserVipPlan 解析缓存值并在 expire 已过时按 free（与 biz-service VipCache 一致；
// 到期降级 job 前的窗口期兜底）。
func resolveUserVipPlan(v string, now time.Time) (string, bool) {
	planType, expireSec, ok := ParseUserVipValue(v)
	if !ok {
		return "", false
	}
	if expireSec > 0 && time.Unix(expireSec, 0).Before(now) {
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

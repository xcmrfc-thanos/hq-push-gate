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
	// userVipBackfillTTL 回源成功后回填 Redis 的 TTL（与 biz-service VipCache 24h 对齐）。
	userVipBackfillTTL = 24 * time.Hour
)

// UserVipStore 权益读取（复核器/建连用）。
type UserVipStore interface {
	// PlanType 返回用户套餐（free|vip1|vip2|vip3）；无缓存/格式非法返回 ("", false)。
	PlanType(ctx context.Context, uid string) (string, bool)
}

// RedisUserVipStore UserVipStore 的 Redis 实现。
type RedisUserVipStore struct {
	rdb        *redis.Client
	breaker    *resilience.Breaker
	entFetcher EntitlementFetcher
	entBreaker *resilience.Breaker
}

func NewRedisUserVipStore(rdb *redis.Client) *RedisUserVipStore { return &RedisUserVipStore{rdb: rdb} }

// WithBreaker 注入 Redis 调用熔断/超时保护（docs/13 §三）。
func (s *RedisUserVipStore) WithBreaker(b *resilience.Breaker) *RedisUserVipStore {
	s.breaker = b
	return s
}

// WithEntitlementBreaker 注入权益回源熔断器（需在 WithEntitlementFallback 前后调用均可）。
func (s *RedisUserVipStore) WithEntitlementBreaker(b *resilience.Breaker) *RedisUserVipStore {
	s.entBreaker = b
	if f, ok := s.entFetcher.(*HTTPEntitlementFetcher); ok && f != nil {
		f.WithBreaker(b)
	}
	return s
}

// WithEntitlementFallback 启用 Redis 未命中时的内部权益回源（BIZ_ENTITLEMENT_URL + HQ_INTERNAL_TOKEN）。
// 任一为空时保持未启用；启用后回源请求受 resilience.Breaker（500ms 短超时）保护并回填 Redis。
func (s *RedisUserVipStore) WithEntitlementFallback(baseURL, token string) *RedisUserVipStore {
	baseURL = strings.TrimSpace(baseURL)
	token = strings.TrimSpace(token)
	if baseURL == "" || token == "" {
		return s
	}
	breaker := s.entBreaker
	if breaker == nil {
		breaker = NewEntitlementBreaker(nil)
	}
	s.entFetcher = NewHTTPEntitlementFetcher(baseURL, token, breaker)
	return s
}

// WithEntitlementFetcher 注入自定义回源实现（单测）。
func (s *RedisUserVipStore) WithEntitlementFetcher(f EntitlementFetcher) *RedisUserVipStore {
	s.entFetcher = f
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
	if err != nil {
		return "", false
	}
	if v == "" {
		return s.fetchEntitlementFallback(ctx, uid)
	}
	return resolveUserVipPlan(v, time.Now())
}

// fetchEntitlementFallback 缓存未命中时回源真实权益并回填 Redis；未配置/失败/熔断返回 ("", false)
// 保持既有优雅降级行为。
func (s *RedisUserVipStore) fetchEntitlementFallback(ctx context.Context, uid string) (string, bool) {
	if s.entFetcher == nil {
		return "", false
	}
	res, found, err := s.entFetcher.Fetch(ctx, uid)
	if err != nil || !found || strings.TrimSpace(res.PlanType) == "" {
		return "", false
	}
	planType, expireSec := res.PlanType, res.ExpireUnixSec
	value := planType + "|" + strconv.FormatInt(expireSec, 10)
	if expireSec > 0 && time.Unix(expireSec, 0).Before(time.Now()) {
		// 回源到已过期权益：按既有口径解析为 free（同时回填 free 墓碑避免反复回源）。
		planType = "free"
		value = planType + "|0"
	}
	_ = s.withGuard(ctx, func(cctx context.Context) error {
		return s.rdb.Set(cctx, UserVipPrefix+uid, value, userVipBackfillTTL).Err()
	})
	return planType, true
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
		var missing []string
		for i, raw := range vals {
			if i >= len(chunk) {
				break
			}
			str, ok := raw.(string)
			if !ok || str == "" {
				missing = append(missing, chunk[i])
				continue
			}
			if pt, ok := resolveUserVipPlan(str, now); ok {
				out[chunk[i]] = pt
			}
		}
		if s.entFetcher != nil {
			for _, uid := range missing {
				if ctx.Err() != nil {
					break
				}
				if pt, ok := s.fetchEntitlementFallback(ctx, uid); ok {
					out[uid] = pt
				}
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

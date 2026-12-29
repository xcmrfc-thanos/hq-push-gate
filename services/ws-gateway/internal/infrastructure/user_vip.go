package infrastructure

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/ws-gateway/internal/application"
)

// UserVipPrefix user_vip 缓存键前缀（与 biz-service VipCache 一致）。
const UserVipPrefix = "user_vip:"

const (
	userVipBatchSize            = 500
	userVipCallTimeout          = 2 * time.Second
	userVipBackfillTTL          = 24 * time.Hour
	entitlementFetchConcurrency = 8
)

// UserVipStore 用户套餐权益读取接口。
type UserVipStore interface {
	// PlanType 返回用户套餐（free|vip1|vip2|vip3）；无缓存或格式非法返回 ("", false)。
	PlanType(ctx context.Context, uid string) (string, bool)
}

// RedisUserVipStore 基于 Redis 的 user_vip 权益缓存读取器（键格式 planType|expireEpochSec），
// 支持缓存未命中时按可选 HTTP 内部接口回源并回填缓存（见 docs/architecture/07-adr.md）。
type RedisUserVipStore struct {
	rdb        *redis.Client
	exec       *resilience.Executor
	entFetcher EntitlementFetcher
	entBreaker *resilience.Breaker
}

// NewRedisUserVipStore 创建默认带 2s 超时保护的 Redis VIP 权益存储。
func NewRedisUserVipStore(rdb *redis.Client) *RedisUserVipStore {
	return &RedisUserVipStore{
		rdb:  rdb,
		exec: resilience.NewExecutor(userVipCallTimeout, nil),
	}
}

// WithBreaker 注入共享 Redis 熔断器。
func (s *RedisUserVipStore) WithBreaker(b *resilience.Breaker) *RedisUserVipStore {
	if b != nil {
		s.exec = resilience.NewExecutor(0, b)
	} else {
		s.exec = resilience.NewExecutor(userVipCallTimeout, nil)
	}
	return s
}

// WithEntitlementBreaker 注入内部权益回源熔断器（在 WithEntitlementFallback 前后调用均可）。
func (s *RedisUserVipStore) WithEntitlementBreaker(b *resilience.Breaker) *RedisUserVipStore {
	s.entBreaker = b
	if f, ok := s.entFetcher.(*HTTPEntitlementFetcher); ok && f != nil {
		f.WithBreaker(b)
	}
	return s
}

// WithEntitlementFallback 启用缓存未命中时的内部 HTTP 权益回源并回填 Redis；任一参数为空则不启用。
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

// WithEntitlementFetcher 注入自定义权益回源实现（测试用）。
func (s *RedisUserVipStore) WithEntitlementFetcher(f EntitlementFetcher) *RedisUserVipStore {
	s.entFetcher = f
	return s
}

// PlanType 读取单个用户的套餐档位，缓存未命中时按需触发回源并回填 Redis。
func (s *RedisUserVipStore) PlanType(ctx context.Context, uid string) (string, bool) {
	var v string
	err := s.exec.DoSync(ctx, func(cctx context.Context) error {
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
		planType = "free"
		value = planType + "|0"
	}
	_ = s.exec.DoSync(ctx, func(cctx context.Context) error {
		return s.rdb.Set(cctx, UserVipPrefix+uid, value, userVipBackfillTTL).Err()
	})
	return planType, true
}

// PlanTypesBatch 批量读取用户套餐（MGET 每批 500 键）；对缓存未命中用户以有界并发回源。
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
		err := s.exec.DoSync(ctx, func(cctx context.Context) error {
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
		if s.entFetcher != nil && len(missing) > 0 {
			s.fetchMissingBounded(ctx, missing, out)
		}
	}
	return out, firstErr
}

func (s *RedisUserVipStore) fetchMissingBounded(ctx context.Context, missing []string, out map[string]string) {
	workers := entitlementFetchConcurrency
	if len(missing) < workers {
		workers = len(missing)
	}
	jobs := make(chan string, len(missing))
	for _, uid := range missing {
		jobs <- uid
	}
	close(jobs)

	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for uid := range jobs {
				if ctx.Err() != nil {
					return
				}
				if pt, ok := s.fetchEntitlementFallback(ctx, uid); ok {
					mu.Lock()
					out[uid] = pt
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
}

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

// ParseUserVipValue 解析缓存值 `planType|expireEpochSec`（expire 段可为空或 0）。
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

var _ application.UserVipReader = (*RedisUserVipStore)(nil)

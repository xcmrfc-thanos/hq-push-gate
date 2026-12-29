package channel

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Limits 渠道级与单用户级日额度配置（<=0 表示不限；参见 docs/ops/security/anti-abuse.md）。
type Limits struct {
	MailDaily     int64
	SmsDaily      int64
	SmsUserDaily  int64
	MailUserDaily int64
}

// CircuitBreaker 通知成本熔断与日配额计数器（基于 Redis rl: 键位，按北京时间日界清零）。
type CircuitBreaker struct {
	rdb    *redis.Client
	limits Limits
}

// NewCircuitBreaker 创建成本熔断计数器；rdb 为 nil 时退化为不限流以保障告警可达。
func NewCircuitBreaker(rdb *redis.Client, limits Limits) *CircuitBreaker {
	return &CircuitBreaker{rdb: rdb, limits: limits}
}

var cstLoc = time.FixedZone("CST", 8*3600)

func cstNow() time.Time { return time.Now().In(cstLoc) }

func cstDay() string { return cstNow().Format("20060102") }

func cstEOD() time.Duration {
	n := cstNow()
	next := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, cstLoc).Add(24 * time.Hour)
	eod := next.Sub(time.Now())
	if eod <= 0 {
		return 24 * time.Hour
	}
	return eod
}

func dayKey(scope string) string {
	return fmt.Sprintf("rl:%s:daily:%s", scope, cstDay())
}

func userChannelDayKey(ch, userID string) string {
	return fmt.Sprintf("rl:%s:user:%s:%s", ch, userID, cstDay())
}

func userDailyPushKey(userID string) string {
	return fmt.Sprintf("rl:user:daily:%s:%s", userID, cstDay())
}

// HasRedis 返回当前熔断器是否已挂载 Redis 客户端。
func (b *CircuitBreaker) HasRedis() bool {
	return b != nil && b.rdb != nil
}

// Allow 只读检查指定渠道与用户当日是否仍在额度内（单次 MGET 合并查询，不递增计数）。
func (b *CircuitBreaker) Allow(ctx context.Context, ch string, userID string) bool {
	if b == nil || b.rdb == nil {
		return true
	}
	ch = NormalizeChannelName(ch)
	var keys [2]string
	var caps [2]int64
	n := 0
	switch ch {
	case "mail":
		if b.limits.MailDaily > 0 {
			keys[n] = dayKey("mail")
			caps[n] = b.limits.MailDaily
			n++
		}
		if userID != "" && b.limits.MailUserDaily > 0 {
			keys[n] = userChannelDayKey("mail", userID)
			caps[n] = b.limits.MailUserDaily
			n++
		}
	case "sms":
		if b.limits.SmsDaily > 0 {
			keys[n] = dayKey("sms")
			caps[n] = b.limits.SmsDaily
			n++
		}
		if userID != "" && b.limits.SmsUserDaily > 0 {
			keys[n] = userChannelDayKey("sms", userID)
			caps[n] = b.limits.SmsUserDaily
			n++
		}
	}
	if n == 0 {
		return true
	}
	vals, err := b.rdb.MGet(ctx, keys[:n]...).Result()
	if err != nil {
		return true
	}
	for i := 0; i < n && i < len(vals); i++ {
		if vals[i] == nil {
			continue
		}
		var count int64
		switch v := vals[i].(type) {
		case string:
			parsed, perr := strconv.ParseInt(v, 10, 64)
			if perr != nil {
				continue
			}
			count = parsed
		case int64:
			count = v
		default:
			continue
		}
		if count >= caps[i] {
			return false
		}
	}
	return true
}

// Confirm 发送成功后通过单次 Redis Pipeline 原子递增渠道与用户当日计数并设置午夜过期。
func (b *CircuitBreaker) Confirm(ctx context.Context, ch string, userID string) {
	if b == nil || b.rdb == nil {
		return
	}
	ch = NormalizeChannelName(ch)
	eod := cstEOD()
	pipe := b.rdb.Pipeline()
	dk := dayKey(ch)
	pipe.Incr(ctx, dk)
	pipe.Expire(ctx, dk, eod)
	if userID != "" {
		uk := userChannelDayKey(ch, userID)
		pipe.Incr(ctx, uk)
		pipe.Expire(ctx, uk, eod)
	}
	_, _ = pipe.Exec(ctx)
}

// AcquireUserDaily 原子占用用户每日总推送配额（user_vip.daily_push_limit）；
// 返回 (allowed, err)：超限时返回 (false, nil)，Redis 异常时返回 err 供上层回退 PG 计数。
func (b *CircuitBreaker) AcquireUserDaily(ctx context.Context, userID string, limit int) (bool, error) {
	if limit <= 0 || userID == "" {
		return true, nil
	}
	if b == nil || b.rdb == nil {
		return false, fmt.Errorf("redis client not configured")
	}
	key := userDailyPushKey(userID)
	eod := cstEOD()
	pipe := b.rdb.Pipeline()
	incrCmd := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, eod)
	if _, err := pipe.Exec(ctx); err != nil {
		return false, err
	}
	return incrCmd.Val() <= int64(limit), nil
}

// ReleaseUserDaily 在下游因静默时段等原因跳过发送时归还预占的用户日配额。
func (b *CircuitBreaker) ReleaseUserDaily(ctx context.Context, userID string) {
	if b == nil || b.rdb == nil || userID == "" {
		return
	}
	_ = b.rdb.Decr(ctx, userDailyPushKey(userID)).Err()
}

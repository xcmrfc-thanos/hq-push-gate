// 服务商回调入口（Gin 版）：EventBridge 邮件事件（投递回执/退订）。
package transport

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/repository"
)

// RuleBcastPublisher 向 rule_bcast 发规则撤销事件的接口（kafkax 适配）。
type RuleBcastPublisher interface {
	PublishRuleDelete(ctx context.Context, msg *hqv1.RuleMsg) error
}

// HookStore 服务商回调所需的持久化能力（*repository.PGStore 实现；单测可替换）。
type HookStore interface {
	UnsubscribeByEmail(ctx context.Context, email string) (*repository.UnsubResult, error)
	RecordDeliveryReceipt(ctx context.Context, email, status string) error
}

// HookReplayStore 回调 nonce 防重放存储（Redis SET NX EX 600 / 内存实现）。
type HookReplayStore interface {
	Claim(ctx context.Context, nonce string, ttl time.Duration) (claimed bool, err error)
}

const (
	hookTimestampWindow = 300 * time.Second
	hookNonceTTL        = 600 * time.Second
)

type hookConfig struct {
	replay HookReplayStore
	now    func() time.Time
}

// HookOption 回调处理器可选依赖。
type HookOption func(*hookConfig)

// WithHookRedis 使用 Redis SET NX EX 600 做 nonce 防重放。
func WithHookRedis(rdb *redis.Client) HookOption {
	return func(c *hookConfig) {
		if rdb != nil {
			c.replay = &redisHookReplay{r: rdb}
		}
	}
}

// WithHookReplayStore 注入自定义防重放存储（单测/自定义部署）。
func WithHookReplayStore(s HookReplayStore) HookOption {
	return func(c *hookConfig) {
		if s != nil {
			c.replay = s
		}
	}
}

// WithHookClock 注入时钟（单测时间窗口）。
func WithHookClock(now func() time.Time) HookOption {
	return func(c *hookConfig) {
		if now != nil {
			c.now = now
		}
	}
}

type redisHookReplay struct{ r *redis.Client }

func (s *redisHookReplay) Claim(ctx context.Context, nonce string, ttl time.Duration) (bool, error) {
	return s.r.SetNX(ctx, "notify:hook:nonce:"+nonce, "1", ttl).Result()
}

type memoryHookReplay struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

func newMemoryHookReplay() *memoryHookReplay {
	return &memoryHookReplay{seen: make(map[string]time.Time)}
}

func (m *memoryHookReplay) Claim(_ context.Context, nonce string, ttl time.Duration) (bool, error) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if exp, ok := m.seen[nonce]; ok && exp.After(now) {
		return false, nil
	}
	if len(m.seen) > 4096 {
		for k, exp := range m.seen {
			if !exp.After(now) {
				delete(m.seen, k)
			}
		}
	}
	if ttl <= 0 {
		ttl = hookNonceTTL
	}
	m.seen[nonce] = now.Add(ttl)
	return true, nil
}

// RegisterHooks 挂载 /internal/hooks/* 到 Gin 路由器。
// 公网入口禁止 X-Internal-Token 明文回退：统一校验专用 hookSecret 的 HMAC 签名、
// ±300s 时间戳窗口与 nonce 防重放（Redis SET NX EX 600；无 Redis 时内存兜底）。
func RegisterHooks(r *gin.Engine, store HookStore, bcast RuleBcastPublisher,
	internalToken, hookSecret string, log interface {
		Error(msg string, args ...any)
	}, opts ...HookOption) {
	cfg := hookConfig{replay: newMemoryHookReplay(), now: time.Now}
	for _, opt := range opts {
		opt(&cfg)
	}
	// internalToken 参数仅为向后兼容保留；公网回调入口绝不接受内部令牌回退。
	_ = internalToken

	verify := func(c *gin.Context, body []byte) (bool, bool) {
		ok, err := authHookRequest(c, body, hookSecret, cfg.replay, cfg.now())
		if err != nil {
			log.Error("hook replay protection failed", "err", err)
			httpx.GinErr(c, http.StatusServiceUnavailable, 50304, "replay protection unavailable")
			return false, true
		}
		if !ok {
			httpx.GinErr(c, http.StatusUnauthorized, 40102, "unauthorized")
			return false, false
		}
		return true, false
	}

	r.POST("/internal/hooks/dmail", func(c *gin.Context) {
		body, err := readBody(c)
		if err != nil {
			httpx.GinErr(c, http.StatusBadRequest, 40006, "read body failed")
			return
		}
		if ok, _ := verify(c, body); !ok {
			return
		}
		var evt struct {
			Type   string `json:"type"`
			Source string `json:"source"`
			Data   struct {
				ToAddress string `json:"toAddress"`
				Subject   string `json:"subject"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &evt); err != nil || evt.Type == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40007, "invalid event body")
			return
		}

		switch evt.Type {
		case "dm:Feedback:Unsubscribe":
			if store == nil {
				httpx.GinErr(c, http.StatusServiceUnavailable, 50304, "unsubscribe store unavailable")
				return
			}
			res, err := store.UnsubscribeByEmail(c.Request.Context(), evt.Data.ToAddress)
			if err != nil {
				log.Error("unsubscribe by email failed", "err", err)
				httpx.GinErr(c, http.StatusServiceUnavailable, 50304, "unsubscribe failed")
				return
			}
			for _, r2 := range res.Rules {
				msg := hqv1.RuleMsg{
					RuleId:      r2.ID,
					Version:     r2.Version, // RETURNING 已返回 version+1 后的新版本，勿重复 +1
					Op:          "DELETE",
					Market:      hqv1.Market(hqv1.Market_value[r2.Market]),
					Symbol:      r2.Symbol,
					Type:        hqv1.RuleType(hqv1.RuleType_value[r2.RuleType]),
					Condition:   r2.Condition,
					CooldownSec: int32(r2.CooldownSec),
				}
				if bcast != nil {
					if err := bcast.PublishRuleDelete(c.Request.Context(), &msg); err != nil {
						log.Error("publish rule delete failed", "rule_id", r2.ID, "err", err)
					}
				}
			}
			log.Error("unsubscribe by email processed", "event", evt.Type,
				"email", obs.MaskEmail(evt.Data.ToAddress), "user", res.UserID, "rules_disabled", len(res.Rules))
		case "dm:Deliver:Succeed", "dm:Deliver:Fail":
			status := "SENT"
			if evt.Type == "dm:Deliver:Fail" {
				status = "FAIL"
			}
			if store != nil {
				if err := store.RecordDeliveryReceipt(c.Request.Context(), evt.Data.ToAddress, status); err != nil {
					log.Error("record receipt failed", "err", err)
				}
			}
		}
		httpx.GinOK(c, http.StatusOK, gin.H{})
	})

	r.POST("/internal/hooks/sms", func(c *gin.Context) {
		body, err := readBody(c)
		if err != nil {
			httpx.GinErr(c, http.StatusBadRequest, 40006, "read body failed")
			return
		}
		if ok, _ := verify(c, body); !ok {
			return
		}
		httpx.GinOK(c, http.StatusOK, gin.H{})
	})
}

// authHookRequest 校验签名 + 时间戳窗口 + nonce 防重放。
func authHookRequest(c *gin.Context, body []byte, hookSecret string, replay HookReplayStore, now time.Time) (bool, error) {
	if !validHookSignature(c, body, hookSecret) {
		return false, nil
	}
	ts, ok := parseHookTimestamp(c.GetHeader("X-Hook-Timestamp"))
	if !ok {
		return false, nil
	}
	delta := now.Sub(ts)
	if delta < -hookTimestampWindow || delta > hookTimestampWindow {
		return false, nil
	}
	nonce := strings.TrimSpace(c.GetHeader("X-Hook-Nonce"))
	if nonce == "" || len(nonce) > 256 {
		return false, nil
	}
	if replay == nil {
		replay = newMemoryHookReplay()
	}
	claimed, err := replay.Claim(c.Request.Context(), nonce, hookNonceTTL)
	if err != nil {
		return false, err
	}
	return claimed, nil
}

// validHookSignature 使用专用 hookSecret 计算 HMAC-SHA256 并恒定时间比较。
func validHookSignature(c *gin.Context, body []byte, hookSecret string) bool {
	if hookSecret == "" {
		return false
	}
	sig := strings.ToLower(strings.TrimSpace(c.GetHeader("X-Hook-Sign")))
	if sig == "" {
		return false
	}
	if strings.HasPrefix(sig, "sha256=") {
		sig = strings.TrimPrefix(sig, "sha256=")
	}
	mac := hmac.New(sha256.New, []byte(hookSecret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) == 1
}

// parseHookTimestamp 解析 X-Hook-Timestamp：支持秒/毫秒 Unix 时间戳与 RFC3339。
func parseHookTimestamp(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n > 1e11 || n < -1e11 {
			return time.UnixMilli(n), true
		}
		return time.Unix(n, 0), true
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// authHookBody 旧签名兼容测试辅助：内部令牌回退已移除，仅校验签名与时间窗口。
func authHookBody(c *gin.Context, body []byte, _, hookSecret string) bool {
	if !validHookSignature(c, body, hookSecret) {
		return false
	}
	ts, ok := parseHookTimestamp(c.GetHeader("X-Hook-Timestamp"))
	if !ok {
		return false
	}
	delta := time.Since(ts)
	return delta >= -hookTimestampWindow && delta <= hookTimestampWindow
}

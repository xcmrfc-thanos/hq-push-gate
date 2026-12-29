package transport

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"log/slog"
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
	"github.com/hqpush/gate/services/notify/internal/infrastructure/repository"
)

// RuleBcastPublisher 向 rule_bcast 发布规则撤销事件的接口。
type RuleBcastPublisher interface {
	PublishRuleDelete(ctx context.Context, msg *hqv1.RuleMsg) error
}

// HookStore 服务商回调所需的持久化能力（退订与投递回执）。
type HookStore interface {
	UnsubscribeByEmail(ctx context.Context, email string) (*repository.UnsubResult, error)
	RecordDeliveryReceipt(ctx context.Context, email, status string) error
}

// HookReplayStore 回调 nonce 防重放存储接口（Redis SET NX EX 600 或进程内回退实现）。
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

// HookOption 服务商回调处理器的可选配置函数。
type HookOption func(*hookConfig)

// WithHookRedis 注入 Redis 客户端执行 nonce 防重放（SET NX EX 600）。
func WithHookRedis(rdb *redis.Client) HookOption {
	return func(c *hookConfig) {
		if rdb != nil {
			c.replay = &redisHookReplay{r: rdb}
		}
	}
}

// WithHookReplayStore 注入自定义防重放存储（供单测或自定义部署使用）。
func WithHookReplayStore(s HookReplayStore) HookOption {
	return func(c *hookConfig) {
		if s != nil {
			c.replay = s
		}
	}
}

// WithHookClock 注入时钟函数（单测时间窗口校验）。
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

// RegisterHooks 挂载 /internal/hooks/* 服务商回调入口（dmail 与 sms）。
// 强制校验基于 hookSecret 的防重放签名（HMAC-SHA256 绑定 ts + "." + nonce + "." + sha256Hex(body)）、
// ±300s 时间窗口与 nonce 唯一性（参见 docs/architecture/05-security-and-api.md）。
func RegisterHooks(r *gin.Engine, store HookStore, bcast RuleBcastPublisher,
	hookSecret string, log *slog.Logger, opts ...HookOption) {
	if log == nil {
		log = slog.Default()
	}
	cfg := hookConfig{replay: newMemoryHookReplay(), now: time.Now}
	for _, opt := range opts {
		opt(&cfg)
	}

	verify := func(c *gin.Context, body []byte) bool {
		ok, err := authHookRequest(c, body, hookSecret, cfg.replay, cfg.now())
		if err != nil {
			log.Error("hook replay protection failed", "err", err)
			httpx.GinErr(c, http.StatusServiceUnavailable, 50304, "replay protection unavailable")
			return false
		}
		if !ok {
			httpx.GinErr(c, http.StatusUnauthorized, 40102, "unauthorized")
			return false
		}
		return true
	}

	limitBody := httpx.MaxBodyMiddleware(maxInternalBodyBytes)

	r.POST("/internal/hooks/dmail", limitBody, func(c *gin.Context) {
		body, err := readBody(c)
		if err != nil {
			httpx.GinErr(c, http.StatusBadRequest, 40006, "read body failed")
			return
		}
		if !verify(c, body) {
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
					Version:     r2.Version,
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
			log.Info("unsubscribe by email processed", "event", evt.Type,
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

	r.POST("/internal/hooks/sms", limitBody, func(c *gin.Context) {
		body, err := readBody(c)
		if err != nil {
			httpx.GinErr(c, http.StatusBadRequest, 40006, "read body failed")
			return
		}
		if !verify(c, body) {
			return
		}
		httpx.GinOK(c, http.StatusOK, gin.H{})
	})
}

func authHookRequest(c *gin.Context, body []byte, hookSecret string, replay HookReplayStore, now time.Time) (bool, error) {
	tsRaw := strings.TrimSpace(c.GetHeader("X-Hook-Timestamp"))
	nonce := strings.TrimSpace(c.GetHeader("X-Hook-Nonce"))
	if tsRaw == "" || nonce == "" || len(nonce) > 256 {
		return false, nil
	}
	ts, ok := parseHookTimestamp(tsRaw)
	if !ok {
		return false, nil
	}
	delta := now.Sub(ts)
	if delta < -hookTimestampWindow || delta > hookTimestampWindow {
		return false, nil
	}
	if !validHookSignature(c.GetHeader("X-Hook-Sign"), tsRaw, nonce, body, hookSecret) {
		return false, nil
	}
	if replay == nil {
		replay = newMemoryHookReplay()
	}
	return replay.Claim(c.Request.Context(), nonce, hookNonceTTL)
}

// validHookSignature 使用专用 hookSecret 对 ts + "." + nonce + "." + sha256Hex(body) 计算 HMAC-SHA256，
// 将时间戳与随机串密码学绑定到请求体，彻底阻断重放与头篡改。
func validHookSignature(sigHeader, tsRaw, nonce string, body []byte, hookSecret string) bool {
	if hookSecret == "" || tsRaw == "" || nonce == "" {
		return false
	}
	sig := strings.ToLower(strings.TrimSpace(sigHeader))
	if sig == "" {
		return false
	}
	sig = strings.TrimPrefix(sig, "sha256=")
	bodySum := sha256.Sum256(body)
	mac := hmac.New(sha256.New, []byte(hookSecret))
	mac.Write([]byte(tsRaw + "." + nonce + "." + hex.EncodeToString(bodySum[:])))
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) == 1
}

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

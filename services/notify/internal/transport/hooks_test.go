package transport

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/services/notify/internal/repository"
)

type fakeHookStore struct {
	mu          sync.Mutex
	unsubResult *repository.UnsubResult
	unsubErr    error
	unsubCalls  int
	receipts    []string
}

func (f *fakeHookStore) UnsubscribeByEmail(context.Context, string) (*repository.UnsubResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unsubCalls++
	return f.unsubResult, f.unsubErr
}

func (f *fakeHookStore) RecordDeliveryReceipt(_ context.Context, email, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.receipts = append(f.receipts, email+":"+status)
	return nil
}

type fakeRuleBcast struct {
	mu   sync.Mutex
	msgs []*hqv1.RuleMsg
}

func (f *fakeRuleBcast) PublishRuleDelete(_ context.Context, msg *hqv1.RuleMsg) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, msg)
	return nil
}

type fakeHookReplay struct {
	mu      sync.Mutex
	claimed map[string]bool
	ttls    []time.Duration
	err     error
}

func (f *fakeHookReplay) Claim(_ context.Context, nonce string, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ttls = append(f.ttls, ttl)
	if f.err != nil {
		return false, f.err
	}
	if f.claimed == nil {
		f.claimed = make(map[string]bool)
	}
	if f.claimed[nonce] {
		return false, nil
	}
	f.claimed[nonce] = true
	return true, nil
}

func hookSign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func signedHookRequest(path, body, secret string, ts time.Time, nonce string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	raw := []byte(body)
	req.Header.Set("X-Hook-Sign", hookSign(secret, raw))
	req.Header.Set("X-Hook-Timestamp", strconv.FormatInt(ts.Unix(), 10))
	if nonce != "" {
		req.Header.Set("X-Hook-Nonce", nonce)
	}
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestHooksRejectInternalTokenFallbackAndRequireSignatureTimestampNonce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().Truncate(time.Second)
	store := &fakeHookStore{}
	r := gin.New()
	RegisterHooks(r, store, &fakeRuleBcast{}, "internal-token", "hook-secret", testLogger(), WithHookClock(func() time.Time { return now }))

	body := `{"type":"noop"}`
	// 1. 只有内部令牌：公网 hooks 不再接受 X-Internal-Token 明文回退
	req := httptest.NewRequest(http.MethodPost, "/internal/hooks/dmail", bytes.NewBufferString(body))
	req.Header.Set("X-Internal-Token", "internal-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("internal token fallback must be rejected, got %d", w.Code)
	}

	// 2. 缺少时间戳/nonce 的旧式签名请求必须拒绝
	req = httptest.NewRequest(http.MethodPost, "/internal/hooks/dmail", bytes.NewBufferString(body))
	req.Header.Set("X-Hook-Sign", hookSign("hook-secret", []byte(body)))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("missing timestamp/nonce must be rejected, got %d", w.Code)
	}

	// 3. 正确签名 + 时间戳 + nonce -> 200
	req = signedHookRequest("/internal/hooks/dmail", body, "hook-secret", now, "n-ok-1")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("valid hook request status=%d body=%s", w.Code, w.Body.String())
	}

	// 4. 同 nonce 重放 -> 401
	req = signedHookRequest("/internal/hooks/dmail", body, "hook-secret", now, "n-ok-1")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("replayed nonce must be rejected, got %d", w.Code)
	}

	// 5. 时间戳过期 / 超前超过 300s -> 401
	for _, ts := range []time.Time{now.Add(-301 * time.Second), now.Add(301 * time.Second)} {
		req = signedHookRequest("/internal/hooks/sms", body, "hook-secret", ts, "n-ts-"+strconv.FormatInt(ts.Unix(), 10))
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("out-of-window timestamp %s must be rejected, got %d", ts, w.Code)
		}
	}

	// 6. 错误签名 -> 401
	req = signedHookRequest("/internal/hooks/dmail", body, "wrong-secret", now, "n-bad-sign")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature must be rejected, got %d", w.Code)
	}

	// 7. 毫秒时间戳同样支持，且 sms 入口复用同一保护
	req = httptest.NewRequest(http.MethodPost, "/internal/hooks/sms", bytes.NewBufferString(body))
	req.Header.Set("X-Hook-Sign", hookSign("hook-secret", []byte(body)))
	req.Header.Set("X-Hook-Timestamp", strconv.FormatInt(now.UnixMilli(), 10))
	req.Header.Set("X-Hook-Nonce", "n-ms-1")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("millisecond timestamp should be accepted, got %d", w.Code)
	}
}

func TestHooksReplayStoreTTLAndErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().Truncate(time.Second)
	body := `{"type":"noop"}`
	replay := &fakeHookReplay{}
	r := gin.New()
	RegisterHooks(r, &fakeHookStore{}, &fakeRuleBcast{}, "tok", "secret", testLogger(),
		WithHookClock(func() time.Time { return now }), WithHookReplayStore(replay))

	req := signedHookRequest("/internal/hooks/dmail", body, "secret", now, "n-ttl")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if len(replay.ttls) != 1 || replay.ttls[0] != 10*time.Minute {
		t.Fatalf("nonce ttl = %v, want 10m (600s)", replay.ttls)
	}

	// 防重放后端异常时 fail-closed（503），不能放行重放
	replayErr := &fakeHookReplay{err: errors.New("redis down")}
	r2 := gin.New()
	RegisterHooks(r2, &fakeHookStore{}, &fakeRuleBcast{}, "tok", "secret", testLogger(),
		WithHookClock(func() time.Time { return now }), WithHookReplayStore(replayErr))
	req = signedHookRequest("/internal/hooks/dmail", body, "secret", now, "n-err")
	w = httptest.NewRecorder()
	r2.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("replay store failure must fail closed, got %d", w.Code)
	}
}

func TestHooksUnsubscribePublishesReturnedNewVersionWithoutDoubleIncrement(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().Truncate(time.Second)
	store := &fakeHookStore{unsubResult: &repository.UnsubResult{
		UserID: "user-1",
		Rules: []*repository.Rule{{
			ID: "rule-1", UserID: "user-1", Market: "A_SHARE", Symbol: "600000",
			Status: 0, Version: 8, RuleType: "PRICE_ABOVE", Condition: `{"price":10}`, CooldownSec: 60,
		}},
	}}
	bcast := &fakeRuleBcast{}
	r := gin.New()
	RegisterHooks(r, store, bcast, "internal-token", "hook-secret", testLogger(),
		WithHookClock(func() time.Time { return now }))

	body := `{"type":"dm:Feedback:Unsubscribe","data":{"toAddress":"u@example.com"}}`
	req := signedHookRequest("/internal/hooks/dmail", body, "hook-secret", now, "n-unsub")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if store.unsubCalls != 1 {
		t.Fatalf("unsubscribe calls = %d, want 1", store.unsubCalls)
	}
	if len(bcast.msgs) != 1 {
		t.Fatalf("rule_bcast messages = %d, want 1", len(bcast.msgs))
	}
	msg := bcast.msgs[0]
	if msg.RuleId != "rule-1" || msg.Version != 8 || msg.Op != "DELETE" {
		t.Fatalf("unexpected rule_bcast msg: %+v", msg)
	}
	if msg.Version == 9 {
		t.Fatalf("version must use RETURNING new version (8), not +1 again")
	}
}

func TestHooksReplayFromRedisOptionNotNil(t *testing.T) {
	// 无 Redis 单测模式默认内存防重放；WithHookRedis(nil) 也保持内存兜底不 panic
	gin.SetMode(gin.TestMode)
	now := time.Now().Truncate(time.Second)
	r := gin.New()
	RegisterHooks(r, &fakeHookStore{}, &fakeRuleBcast{}, "tok", "secret", testLogger(),
		WithHookClock(func() time.Time { return now }), WithHookRedis(nil))
	body := `{"type":"noop"}`
	req := signedHookRequest("/internal/hooks/dmail", body, "secret", now, "n-mem")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

package transport

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/repository"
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

func hookSignV2(secret, tsRaw, nonce string, body []byte) string {
	sum := sha256.Sum256(body)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tsRaw + "." + nonce + "." + hex.EncodeToString(sum[:])))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func signedHookRequest(path, body, secret string, ts time.Time, nonce string) *http.Request {
	return signedHookRequestRawTS(path, body, secret, strconv.FormatInt(ts.Unix(), 10), nonce)
}

func signedHookRequestRawTS(path, body, secret, tsRaw, nonce string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("X-Hook-Sign", hookSignV2(secret, tsRaw, nonce, []byte(body)))
	req.Header.Set("X-Hook-Timestamp", tsRaw)
	if nonce != "" {
		req.Header.Set("X-Hook-Nonce", nonce)
	}
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestHooksBindTimestampNonceInSignatureAndRejectTampering(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().Truncate(time.Second)
	r := gin.New()
	RegisterHooks(r, &fakeHookStore{}, &fakeRuleBcast{}, "hook-secret", slog.Default(),
		WithHookClock(func() time.Time { return now }))

	body := `{"type":"noop"}`

	// 1. 仅携带内部令牌 -> 401
	req := httptest.NewRequest(http.MethodPost, "/internal/hooks/dmail", bytes.NewBufferString(body))
	req.Header.Set("X-Internal-Token", "internal-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("internal token fallback must be rejected, got %d", w.Code)
	}

	// 2. 仅签 body（未绑定 ts/nonce）的旧式签名 -> 401
	legacyMac := hmac.New(sha256.New, []byte("hook-secret"))
	legacyMac.Write([]byte(body))
	req = httptest.NewRequest(http.MethodPost, "/internal/hooks/dmail", bytes.NewBufferString(body))
	req.Header.Set("X-Hook-Sign", hex.EncodeToString(legacyMac.Sum(nil)))
	req.Header.Set("X-Hook-Timestamp", strconv.FormatInt(now.Unix(), 10))
	req.Header.Set("X-Hook-Nonce", "n-legacy")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("body-only signature must be rejected, got %d", w.Code)
	}

	// 3. 篡改 nonce 或 timestamp 重放有效签名 -> 401
	req = signedHookRequest("/internal/hooks/dmail", body, "hook-secret", now, "n-orig")
	req.Header.Set("X-Hook-Nonce", "n-forged")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("tampered nonce must fail signature verification, got %d", w.Code)
	}
	req = signedHookRequest("/internal/hooks/dmail", body, "hook-secret", now, "n-orig2")
	req.Header.Set("X-Hook-Timestamp", strconv.FormatInt(now.Add(10*time.Second).Unix(), 10))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("tampered timestamp must fail signature verification, got %d", w.Code)
	}

	// 4. 合法 v2 绑定签名 -> 200；同 nonce 重放 -> 401
	req = signedHookRequest("/internal/hooks/dmail", body, "hook-secret", now, "n-ok-1")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("valid hook request status=%d body=%s", w.Code, w.Body.String())
	}
	req = signedHookRequest("/internal/hooks/dmail", body, "hook-secret", now, "n-ok-1")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("replayed nonce must be rejected, got %d", w.Code)
	}

	// 5. 超出 ±300s 窗口 -> 401；毫秒时间戳支持 -> 200
	for _, ts := range []time.Time{now.Add(-301 * time.Second), now.Add(301 * time.Second)} {
		req = signedHookRequest("/internal/hooks/sms", body, "hook-secret", ts, "n-ts-"+strconv.FormatInt(ts.Unix(), 10))
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("out-of-window timestamp %s must be rejected, got %d", ts, w.Code)
		}
	}
	req = signedHookRequestRawTS("/internal/hooks/sms", body, "hook-secret", strconv.FormatInt(now.UnixMilli(), 10), "n-ms-1")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("millisecond timestamp should be accepted, got %d", w.Code)
	}
}

func TestHooksReplayStoreAndUnsubscribe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().Truncate(time.Second)
	replay := &fakeHookReplay{}
	store := &fakeHookStore{unsubResult: &repository.UnsubResult{
		UserID: "user-1",
		Rules: []*repository.Rule{{
			ID: "rule-1", UserID: "user-1", Market: "A_SHARE", Symbol: "600000",
			Status: 0, Version: 8, RuleType: "PRICE_ABOVE", Condition: `{"price":10}`, CooldownSec: 60,
		}},
	}}
	bcast := &fakeRuleBcast{}
	r := gin.New()
	RegisterHooks(r, store, bcast, "secret", slog.Default(),
		WithHookClock(func() time.Time { return now }), WithHookReplayStore(replay), WithHookRedis(nil))

	body := `{"type":"dm:Feedback:Unsubscribe","data":{"toAddress":"u@example.com"}}`
	req := signedHookRequest("/internal/hooks/dmail", body, "secret", now, "n-unsub")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || store.unsubCalls != 1 || len(bcast.msgs) != 1 || bcast.msgs[0].Version != 8 {
		t.Fatalf("unsubscribe mismatch: code=%d calls=%d msgs=%+v", w.Code, store.unsubCalls, bcast.msgs)
	}
	if len(replay.ttls) != 1 || replay.ttls[0] != 10*time.Minute {
		t.Fatalf("nonce ttl = %v, want 10m", replay.ttls)
	}

	r2 := gin.New()
	RegisterHooks(r2, &fakeHookStore{}, &fakeRuleBcast{}, "secret", slog.Default(),
		WithHookClock(func() time.Time { return now }), WithHookReplayStore(&fakeHookReplay{err: errors.New("redis down")}))
	req = signedHookRequest("/internal/hooks/dmail", `{"type":"noop"}`, "secret", now, "n-err")
	w = httptest.NewRecorder()
	r2.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("replay store failure must fail closed 503, got %d", w.Code)
	}
}

package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

type fakePuller struct {
	ackCalls atomic.Int32
	lastULID string
	lastDID  string
	ok       bool
}

func (f *fakePuller) Pull(context.Context, string, int64, int) ([]*domain.AlertRecord, error) {
	return nil, nil
}

func (f *fakePuller) Ack(_ context.Context, userID, deliveryID string) (bool, error) {
	f.ackCalls.Add(1)
	f.lastULID = userID
	f.lastDID = deliveryID
	return f.ok, nil
}

func TestAckRequiresUserID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	p := &fakePuller{ok: true}
	r := NewInternalMux(p, nil, "tok")

	req := httptest.NewRequest(http.MethodPost, "/internal/alerts/ack",
		bytes.NewBufferString(`{"delivery_id":"d-1"}`))
	req.Header.Set("X-Internal-Token", "tok")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing user_id: status=%d body=%s", w.Code, w.Body.String())
	}
	var env struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Code != 40005 {
		t.Fatalf("expected code 40005, got %+v err=%v", env, err)
	}
	if p.ackCalls.Load() != 0 {
		t.Fatal("Ack must not be called when user_id missing")
	}
}

func TestAckPassesUserIDAndDeliveryID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	p := &fakePuller{ok: true}
	r := NewInternalMux(p, nil, "tok")

	req := httptest.NewRequest(http.MethodPost, "/internal/alerts/ack",
		bytes.NewBufferString(`{"delivery_id":"d-1","user_id":"u-owner"}`))
	req.Header.Set("X-Internal-Token", "tok")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if p.lastULID != "u-owner" || p.lastDID != "d-1" {
		t.Fatalf("Ack args = (%q,%q), want (u-owner,d-1)", p.lastULID, p.lastDID)
	}
}

// ownerPullStore 模拟 alert_record 归属：不同 user_id 不能 ACK 他人记录（契约 K3）。
type ownerPullStore struct {
	owners map[string]string
}

func (o *ownerPullStore) PullPending(context.Context, string, int64, int, time.Time, time.Duration) ([]*domain.AlertRecord, error) {
	return nil, nil
}

func (o *ownerPullStore) Ack(_ context.Context, userID, deliveryID string) (bool, error) {
	return o.owners[deliveryID] == userID, nil
}

func TestAckCannotAcknowledgeOtherUsersRecord(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &ownerPullStore{owners: map[string]string{"d-1": "u-owner"}}
	svc := application.NewPullService(store, time.Hour)
	r := NewInternalMux(svc, nil, "tok")

	post := func(body string) bool {
		req := httptest.NewRequest(http.MethodPost, "/internal/alerts/ack", bytes.NewBufferString(body))
		req.Header.Set("X-Internal-Token", "tok")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var env struct {
			Data map[string]bool `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return env.Data["updated"]
	}

	if post(`{"delivery_id":"d-1","user_id":"u-intruder"}`) {
		t.Fatal("intruder must not ACK another user's delivery")
	}
	if !post(`{"delivery_id":"d-1","user_id":"u-owner"}`) {
		t.Fatal("owner should ACK own delivery")
	}
}

type loggingRadarStore struct {
	fakeRadarStore
	logs []*application.SendLogRow
}

func (l *loggingRadarStore) InsertSendLogs(_ context.Context, logs []*application.SendLogRow) error {
	l.logs = append(l.logs, logs...)
	return nil
}

func TestRadarSendRetries5xxAndLogsSuccess(t *testing.T) {
	store := &loggingRadarStore{}
	attempts := 0
	status, latency, err := radarSend(context.Background(), radarSendOpts{
		store: store, userID: "u-1", eventID: "e-1", ruleID: "r-1",
		channelName: "webhook", provider: "webhook", recipient: "https://example.com/hook",
		operation: func(context.Context) (int, int64, string, error) {
			attempts++
			if attempts < 3 {
				return 500, 11, "", errors.New("webhook http 500")
			}
			return 200, 22, "msg-ok", nil
		},
	})
	if err != nil || status != 200 || latency != 22 {
		t.Fatalf("status=%d latency=%d err=%v", status, latency, err)
	}
	if attempts != 3 {
		t.Fatalf("expected 3 attempts on 5xx, got %d", attempts)
	}
	if len(store.logs) != 1 || store.logs[0].Status != "SENT" || store.logs[0].ProviderMsgID != "msg-ok" {
		t.Fatalf("unexpected send logs: %+v", store.logs)
	}
}

func TestRadarSendDoesNotRetry4xxAndLogsFailure(t *testing.T) {
	store := &loggingRadarStore{}
	attempts := 0
	_, _, err := radarSend(context.Background(), radarSendOpts{
		store: store, userID: "u-1", eventID: "e-1", ruleID: "r-1",
		channelName: "webhook", provider: "webhook", recipient: "https://example.com/hook",
		operation: func(context.Context) (int, int64, string, error) {
			attempts++
			return 400, 9, "", errors.New("webhook http 400")
		},
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if attempts != 1 {
		t.Fatalf("4xx must not retry, attempts=%d", attempts)
	}
	if len(store.logs) != 1 || store.logs[0].Status != "FAIL" || store.logs[0].Error == "" {
		t.Fatalf("unexpected send logs: %+v", store.logs)
	}
}

func TestRadarHookWecomReturnsClearBindHint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterRadarHook(r, fakeRadarStore{vip: &application.VipRow{}}, nil, "tok-wecom")
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/hooks/radar",
		bytes.NewBufferString(`{"user_id":"u-1","radar_id":"r-1","radar_name":"测试","channel":"wecom","symbols":[{"symbol":"600519","last":1500,"pct":1.2}]}`))
	req.Header.Set("X-Internal-Token", "tok-wecom")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", w.Code, w.Body.String())
	}
	var env struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Code != 40010 ||
		!bytes.Contains([]byte(env.Msg), []byte("multi-endpoint")) {
		t.Fatalf("expected clear wecom bind hint, got %+v err=%v", env, err)
	}
}

func TestRadarSendSanitizesSecretInSendLog(t *testing.T) {
	store := &loggingRadarStore{}
	_, _, err := radarSend(context.Background(), radarSendOpts{
		store: store, userID: "u-1", eventID: "e-1", ruleID: "r-1",
		channelName: "feishu", provider: "feishu",
		recipient: "https://open.feishu.cn/hook/a|super-secret-key|keyword",
		operation: func(context.Context) (int, int64, string, error) {
			return 200, 5, "ok", nil
		},
	})
	if err != nil {
		t.Fatalf("radarSend unexpected error: %v", err)
	}
	if len(store.logs) != 1 {
		t.Fatalf("expected 1 send log, got %d", len(store.logs))
	}
	got := store.logs[0].Recipient
	if got != "https://open.feishu.cn/hook/a" {
		t.Fatalf("send log recipient = %q, want sanitized url", got)
	}
	if bytes.Contains([]byte(got), []byte("super-secret-key")) {
		t.Fatalf("send log recipient leaked secret: %q", got)
	}
}

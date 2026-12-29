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

func TestAckRequiresUserIDAndChecksOwnership(t *testing.T) {
	gin.SetMode(gin.TestMode)
	p := &fakePuller{ok: true}
	r := NewInternalMux(p, nil, "tok", nil, nil)

	req := httptest.NewRequest(http.MethodPost, "/internal/alerts/ack",
		bytes.NewBufferString(`{"delivery_id":"d-1"}`))
	req.Header.Set("X-Internal-Token", "tok")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || p.ackCalls.Load() != 0 {
		t.Fatalf("missing user_id must return 400: code=%d calls=%d", w.Code, p.ackCalls.Load())
	}

	req = httptest.NewRequest(http.MethodPost, "/internal/alerts/ack",
		bytes.NewBufferString(`{"delivery_id":"d-1","user_id":"u-owner"}`))
	req.Header.Set("X-Internal-Token", "tok")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || p.lastULID != "u-owner" || p.lastDID != "d-1" {
		t.Fatalf("ack mismatch: code=%d uid=%q did=%q", w.Code, p.lastULID, p.lastDID)
	}
}

type ownerPullStore struct{ owners map[string]string }

func (o *ownerPullStore) PullPending(context.Context, string, int64, int, time.Time, time.Duration) ([]*domain.AlertRecord, error) {
	return nil, nil
}
func (o *ownerPullStore) Ack(_ context.Context, userID, deliveryID string) (bool, error) {
	return o.owners[deliveryID] == userID, nil
}

func TestAckCannotAcknowledgeOtherUsersRecordAndReadyzChecksHealth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &ownerPullStore{owners: map[string]string{"d-1": "u-owner"}}
	svc := application.NewPullService(store, time.Hour)
	readyErr := errors.New("pg down")
	r := NewInternalMux(svc, nil, "tok", nil, func(context.Context) error { return readyErr })

	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz with error must return 503, got %d", w.Code)
	}
	readyErr = nil
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("/readyz healthy must return 200, got %d", w.Code)
	}

	post := func(body string) bool {
		req := httptest.NewRequest(http.MethodPost, "/internal/alerts/ack", bytes.NewBufferString(body))
		req.Header.Set("X-Internal-Token", "tok")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var env struct {
			Data map[string]bool `json:"data"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &env)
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

func TestRadarSendRetryPolicyAndRecipientSanitization(t *testing.T) {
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
	if err != nil || status != 200 || latency != 22 || attempts != 3 || len(store.logs) != 1 || store.logs[0].Status != "SENT" {
		t.Fatalf("5xx retry mismatch: st=%d lat=%d err=%v attempts=%d logs=%+v", status, latency, err, attempts, store.logs)
	}

	store2 := &loggingRadarStore{}
	attempts2 := 0
	_, _, err = radarSend(context.Background(), radarSendOpts{
		store: store2, userID: "u-1", eventID: "e-2", ruleID: "r-1",
		channelName: "feishu", provider: "feishu",
		recipient: "https://open.feishu.cn/hook/a|super-secret-key",
		operation: func(context.Context) (int, int64, string, error) {
			attempts2++
			return 400, 9, "", errors.New("webhook http 400")
		},
	})
	if err == nil || attempts2 != 1 || len(store2.logs) != 1 || store2.logs[0].Recipient != "https://open.feishu.cn/hook/a" {
		t.Fatalf("4xx/sanitize mismatch: err=%v attempts=%d logs=%+v", err, attempts2, store2.logs)
	}
}

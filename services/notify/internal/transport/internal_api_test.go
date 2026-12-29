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
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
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

type stubChannelSender struct {
	name string
	fn   func(context.Context, channel.OutboundMessage) (string, error)
}

func (s *stubChannelSender) Name() string { return s.name }
func (s *stubChannelSender) Send(ctx context.Context, msg channel.OutboundMessage) (string, error) {
	return s.fn(ctx, msg)
}

func TestRadarDeliverReusesSharedPipelineRetryAndSanitization(t *testing.T) {
	store := &loggingRadarStore{}
	attempts := 0
	reg := channel.NewSenderRegistry(&stubChannelSender{
		name: "webhook",
		fn: func(context.Context, channel.OutboundMessage) (string, error) {
			attempts++
			if attempts < 3 {
				return "", errors.New("webhook http 500")
			}
			return "msg-ok", nil
		},
	})
	pipeline := application.NewDirectPipeline(store, reg, nil, nil)
	status, _, err := radarDeliver(context.Background(), pipeline, &application.DeliveryRequest{
		Channel: "webhook", CountQuota: true,
		Message: channel.OutboundMessage{
			UserID: "u-1", EventID: "e-1", RuleID: "r-1", Recipient: "https://example.com/hook",
		},
	})
	if err != nil || status != http.StatusOK || attempts != 3 || len(store.logs) != 1 || store.logs[0].Status != "SENT" {
		t.Fatalf("5xx retry mismatch: st=%d err=%v attempts=%d logs=%+v", status, err, attempts, store.logs)
	}

	store2 := &loggingRadarStore{}
	attempts2 := 0
	reg2 := channel.NewSenderRegistry(&stubChannelSender{
		name: "feishu",
		fn: func(context.Context, channel.OutboundMessage) (string, error) {
			attempts2++
			return "", errors.New("webhook http 400")
		},
	})
	pipeline2 := application.NewDirectPipeline(store2, reg2, nil, nil)
	status2, _, err := radarDeliver(context.Background(), pipeline2, &application.DeliveryRequest{
		Channel: "feishu", CountQuota: true,
		Message: channel.OutboundMessage{
			UserID: "u-1", EventID: "e-2", RuleID: "r-1",
			Recipient: "https://open.feishu.cn/hook/a|super-secret-key",
		},
	})
	if err == nil || status2 != 400 || attempts2 != 1 || len(store2.logs) != 1 || store2.logs[0].Recipient != "https://open.feishu.cn/hook/a" {
		t.Fatalf("4xx/sanitize mismatch: st=%d err=%v attempts=%d logs=%+v", status2, err, attempts2, store2.logs)
	}
}

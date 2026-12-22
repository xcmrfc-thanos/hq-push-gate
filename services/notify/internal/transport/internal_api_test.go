package transport

import (
	"bytes"
	"context"
	"encoding/json"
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

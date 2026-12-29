package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/services/ws-gateway/internal/application"
)

type testAuth struct{ uid string }

func (a testAuth) VerifyToken(token string) (string, error) {
	if token != "ok" {
		return "", context.Canceled
	}
	return a.uid, nil
}

type testSubs struct{}

func (testSubs) Subscribe(context.Context, ...string) error   { return nil }
func (testSubs) Unsubscribe(context.Context, ...string) error { return nil }

type testAcker struct{}

func (testAcker) AckAsync(string, string) {}

type fakeVip struct{ plan string }

func (f fakeVip) PlanType(context.Context, string) (string, bool) { return f.plan, true }

func newWSHub() *application.Hub {
	return application.NewHub(application.NewTotalGauge(prometheus.NewGauge(prometheus.GaugeOpts{Name: "test_ws_total"})))
}

func wsURL(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?token=ok"
}

func wsBaseURL(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
}

func wsURLWithToken(srv *httptest.Server, token string) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?token=" + token
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func sendFrameAndSync(t *testing.T, conn *websocket.Conn, frame string) {
	t.Helper()
	if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
		t.Fatalf("write frame: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`)); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read while waiting pong: %v", err)
		}
		var m struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &m) == nil && m.Type == "pong" {
			return
		}
	}
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(msg)
}

type markingSubs struct {
	testSubs
	mu    sync.Mutex
	conns map[string]int
}

func (m *markingSubs) MarkConn(_ context.Context, userID string) error {
	m.mu.Lock()
	m.conns[userID]++
	m.mu.Unlock()
	return nil
}

func (m *markingSubs) connMarkCount(userID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.conns[userID]
}

type recordingSubs struct {
	mu           sync.Mutex
	subscribed   map[string]int
	unsubscribed map[string]int
}

func newRecordingSubs() *recordingSubs {
	return &recordingSubs{subscribed: map[string]int{}, unsubscribed: map[string]int{}}
}

func (r *recordingSubs) Subscribe(_ context.Context, syms ...string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range syms {
		r.subscribed[s]++
	}
	return nil
}

func (r *recordingSubs) Unsubscribe(_ context.Context, syms ...string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range syms {
		r.unsubscribed[s]++
	}
	return nil
}

func (r *recordingSubs) unsubCount(sym string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.unsubscribed[sym]
}

type lifecycleSubs struct {
	mu          sync.Mutex
	unsubs      map[string]int
	markCount   int
	removeCount int
	removedUIDs []string
}

func newLifecycleSubs() *lifecycleSubs {
	return &lifecycleSubs{unsubs: map[string]int{}}
}

func (l *lifecycleSubs) Subscribe(context.Context, ...string) error { return nil }

func (l *lifecycleSubs) Unsubscribe(_ context.Context, syms ...string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range syms {
		l.unsubs[s]++
	}
	return nil
}

func (l *lifecycleSubs) MarkConn(context.Context, string) error {
	l.mu.Lock()
	l.markCount++
	l.mu.Unlock()
	return nil
}

func (l *lifecycleSubs) RemoveConn(_ context.Context, uid string) error {
	l.mu.Lock()
	l.removeCount++
	l.removedUIDs = append(l.removedUIDs, uid)
	l.mu.Unlock()
	return nil
}

func (l *lifecycleSubs) unsubCount(sym string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.unsubs[sym]
}

func (l *lifecycleSubs) removeCnt() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.removeCount
}

func (l *lifecycleSubs) lastRemovedUID() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.removedUIDs) == 0 {
		return ""
	}
	return l.removedUIDs[len(l.removedUIDs)-1]
}

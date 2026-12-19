package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

func (testAcker) AckAsync(string) {}

func newWSHub() *application.Hub {
	return application.NewHub(application.NewTotalGauge(prometheus.NewGauge(prometheus.GaugeOpts{Name: "test_ws_total"})))
}

func wsURL(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?token=ok"
}

func TestWSServerRejectsAboveMaxConnections(t *testing.T) {
	var rejected atomic.Int32
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000001"}, testSubs{}, hub, testAcker{}, nil, 200, 20, nil).
		WithConnectionLimit(1, func() { rejected.Add(1) })
	srv := httptest.NewServer(s)
	defer srv.Close()

	first, resp, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("first dial failed: %v (resp=%v)", err, resp)
	}
	defer first.Close()

	second, resp2, err2 := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err2 == nil {
		second.Close()
		t.Fatal("second dial should be rejected by max connection cap")
	}
	if resp2 == nil || resp2.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("second dial response=%v err=%v, want HTTP 503", resp2, err2)
	}
	if rejected.Load() != 1 {
		t.Fatalf("rejected callback=%d, want 1", rejected.Load())
	}
	if got := s.ActiveConns(); got != 1 {
		t.Fatalf("active conns=%d, want 1", got)
	}
}

func TestWSServerRejectsWhenDraining(t *testing.T) {
	var rejected atomic.Int32
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000002"}, testSubs{}, hub, testAcker{}, nil, 200, 20, nil).
		WithConnectionLimit(10, func() { rejected.Add(1) })
	s.SetDraining()
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err == nil {
		conn.Close()
		t.Fatal("dial during drain should be rejected")
	}
	if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("response=%v err=%v, want HTTP 503", resp, err)
	}
	if rejected.Load() != 1 {
		t.Fatalf("rejected callback=%d, want 1", rejected.Load())
	}
}

func TestWSServerSendsServerPingKeepalive(t *testing.T) {
	var pings atomic.Int32
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000003"}, testSubs{}, hub, testAcker{}, nil, 200, 20, nil).
		WithConnectionLimit(10, nil).
		WithKeepalive(20*time.Millisecond, 500*time.Millisecond, func() { pings.Add(1) })
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	gotPing := make(chan string, 1)
	conn.SetPingHandler(func(appData string) error {
		select {
		case gotPing <- appData:
		default:
		}
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(time.Second))
	})
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	select {
	case data := <-gotPing:
		if data != "ka" {
			t.Fatalf("ping payload=%q, want ka", data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("did not receive server-side ping within timeout")
	}
	if pings.Load() == 0 {
		t.Fatal("ping metric callback was not invoked")
	}
}

func TestWSServerUnauthorizedDoesNotLeakSlot(t *testing.T) {
	var rejected atomic.Int32
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "u"}, testSubs{}, hub, testAcker{}, nil, 200, 20, nil).
		WithConnectionLimit(1, func() { rejected.Add(1) })
	srv := httptest.NewServer(s)
	defer srv.Close()

	badURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?token=bad"
	_, resp, err := websocket.DefaultDialer.Dial(badURL, nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token: resp=%v err=%v, want 401", resp, err)
	}
	if got := s.ActiveConns(); got != 0 {
		t.Fatalf("active conns after failed auth=%d, want 0", got)
	}
	first, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("valid dial after failed auth should succeed: %v", err)
	}
	first.Close()
}

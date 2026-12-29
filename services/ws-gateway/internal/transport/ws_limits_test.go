package transport

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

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

func TestWSServerRejectsPerUserConnectionLimitWith429(t *testing.T) {
	var rejected atomic.Int32
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000004"}, testSubs{}, hub, testAcker{}, nil, 200, 20, nil).
		WithConnectionLimit(10, func() { rejected.Add(1) }).
		WithMaxConnsPerUser(1)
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
		t.Fatal("second dial for same user should be rejected by per-user cap")
	}
	if resp2 == nil || resp2.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second dial response=%v err=%v, want HTTP 429", resp2, err2)
	}
	if rejected.Load() != 1 {
		t.Fatalf("rejected callback=%d, want 1", rejected.Load())
	}
}

func TestWSServerPerUserLimitConcurrentDialStrictlyCaps(t *testing.T) {
	const maxPerUser = 3
	const attempts = 24
	var rejected atomic.Int32
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000045"}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(100, func() { rejected.Add(1) }).
		WithMaxConnsPerUser(maxPerUser)
	srv := httptest.NewServer(s)
	defer srv.Close()

	type dialResult struct {
		conn *websocket.Conn
		resp *http.Response
		err  error
	}
	results := make([]dialResult, attempts)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			d := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
			conn, resp, err := d.Dial(wsURL(srv), nil)
			results[i] = dialResult{conn: conn, resp: resp, err: err}
		}(i)
	}
	close(start)
	wg.Wait()

	accepted := make([]*websocket.Conn, 0, maxPerUser)
	got429 := 0
	for i, r := range results {
		if r.err == nil {
			if r.conn != nil {
				accepted = append(accepted, r.conn)
			}
			continue
		}
		if r.resp == nil || r.resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("attempt %d: resp=%v err=%v, want 429 or success", i, r.resp, r.err)
		}
		got429++
	}
	if len(accepted) != maxPerUser {
		for _, c := range accepted {
			_ = c.Close()
		}
		t.Fatalf("accepted concurrent conns=%d, want exactly %d", len(accepted), maxPerUser)
	}
	if got429 != attempts-maxPerUser || rejected.Load() != int32(attempts-maxPerUser) {
		for _, c := range accepted {
			_ = c.Close()
		}
		t.Fatalf("429=%d rejectedCallback=%d, want %d", got429, rejected.Load(), attempts-maxPerUser)
	}

	for _, c := range accepted {
		_ = c.Close()
	}
	deadline := time.Now().Add(3 * time.Second)
	var reopened []*websocket.Conn
	for time.Now().Before(deadline) {
		c, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
		if err != nil {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		reopened = append(reopened, c)
		if len(reopened) == maxPerUser {
			break
		}
	}
	if len(reopened) != maxPerUser {
		for _, c := range reopened {
			_ = c.Close()
		}
		t.Fatalf("reopened conns after close=%d, want %d", len(reopened), maxPerUser)
	}
	for _, c := range reopened {
		_ = c.Close()
	}
}

func TestWSServerPerUserReservationReleasedOnUpgradeFailure(t *testing.T) {
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000046"}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil).
		WithMaxConnsPerUser(1)
	srv := httptest.NewServer(s)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/ws?token=ok")
	if err != nil {
		t.Fatalf("non-upgrade request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		t.Fatal("non-upgrade request unexpectedly upgraded")
	}
	if s.ActiveConns() != 0 {
		t.Fatalf("active conns after failed upgrade=%d, want 0", s.ActiveConns())
	}

	conn, dialResp, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial after failed upgrade should succeed: resp=%v err=%v", dialResp, err)
	}
	defer conn.Close()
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

func TestWSServerOriginRejectionDoesNotConsumeTicket(t *testing.T) {
	hub := newWSHub()
	const uid = "01900000-0000-7000-8000-000000000101"
	store := &fakeTicketStore{data: map[string]string{"tk_origin": uid, "tk_429": uid}}
	auth := NewTicketAuth(&fakeInner{uid: "jwt-user"}, store)
	s := NewWSServer(auth, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil).
		WithMaxConnsPerUser(1).
		WithAllowedOrigins([]string{"https://allowed.example"})
	srv := httptest.NewServer(s)
	defer srv.Close()

	badHeader := http.Header{"Origin": []string{"https://evil.example"}}
	_, resp, err := websocket.DefaultDialer.Dial(wsURLWithToken(srv, "tk_origin"), badHeader)
	if err == nil {
		t.Fatal("bad origin dial must be rejected")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad origin response=%v err=%v, want 403", resp, err)
	}
	if !store.has("tk_origin") {
		t.Fatal("origin 403 must not consume one-time ticket")
	}

	goodHeader := http.Header{"Origin": []string{"https://allowed.example"}}
	conn, resp2, err2 := websocket.DefaultDialer.Dial(wsURLWithToken(srv, "tk_origin"), goodHeader)
	if err2 != nil {
		t.Fatalf("allowed origin dial failed: resp=%v err=%v", resp2, err2)
	}
	defer conn.Close()
	if store.has("tk_origin") {
		t.Fatal("successful upgrade must consume ticket")
	}

	_, resp429, err429 := websocket.DefaultDialer.Dial(wsURLWithToken(srv, "tk_429"), goodHeader)
	if err429 == nil {
		t.Fatal("second conn for same user should hit 429")
	}
	if resp429 == nil || resp429.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("429 response=%v err=%v", resp429, err429)
	}
	if !store.has("tk_429") {
		t.Fatal("429 must not consume one-time ticket")
	}
	_ = conn.Close()
	waitUntil(t, 2*time.Second, func() bool { return s.ActiveConns() == 0 }, "per-user slot not released after close")
	conn2, resp3, err3 := websocket.DefaultDialer.Dial(wsURLWithToken(srv, "tk_429"), goodHeader)
	if err3 != nil {
		t.Fatalf("ticket after 429 retry failed: resp=%v err=%v", resp3, err3)
	}
	defer conn2.Close()
	if store.has("tk_429") {
		t.Fatal("ticket should be consumed on successful retry")
	}
}

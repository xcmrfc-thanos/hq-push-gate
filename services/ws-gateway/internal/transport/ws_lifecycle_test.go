package transport

import (
	"context"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hqpush/gate/packages/contract/wsproto"
)

func TestWSServerMarksConnOnRegister(t *testing.T) {
	hub := newWSHub()
	uid := "01900000-0000-7000-8000-000000000005"
	subs := &markingSubs{conns: make(map[string]int)}
	s := NewWSServer(testAuth{uid: uid}, subs, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	waitUntil(t, 2*time.Second, func() bool { return subs.connMarkCount(uid) == 1 }, "MarkConn not called on connect")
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

func TestWSServerRateLimitKickExitsWithoutDeadlock(t *testing.T) {
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000021"}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 1, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`))
	time.Sleep(5 * time.Millisecond)
	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`))

	waitUntil(t, 3*time.Second, func() bool {
		return s.ActiveConns() == 0 && hub.Count() == 0
	}, "rate-limit kicked conn did not clean up")
}

func TestWSServerDrainSendsCloseFrameAndWaitsForCleanup(t *testing.T) {
	hub := newWSHub()
	const uid = "01900000-0000-7000-8000-000000000102"
	const sym = "A_SHARE:600000"
	subs := newLifecycleSubs()
	s := NewWSServer(testAuth{uid: uid}, subs, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()
	sendFrameAndSync(t, conn, `{"type":"sub","symbols":["A_SHARE:600000"]}`)
	waitUntil(t, 2*time.Second, func() bool { return hub.Count() == 1 }, "conn not registered")

	drainDone := make(chan int, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		drainDone <- s.Drain(ctx)
	}()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, readErr := conn.ReadMessage(); readErr == nil {
		t.Fatal("expected server Close frame error, got nil")
	} else if ce, ok := readErr.(*websocket.CloseError); ok && ce.Code != websocket.CloseGoingAway {
		t.Fatalf("close code=%d, want %d", ce.Code, websocket.CloseGoingAway)
	}

	select {
	case remaining := <-drainDone:
		if remaining != 0 {
			t.Fatalf("Drain remaining=%d, want 0", remaining)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Drain did not finish")
	}
	if hub.Count() != 0 {
		t.Fatalf("hub count after drain=%d, want 0", hub.Count())
	}
	if got := subs.unsubCount(sym); got != 1 {
		t.Fatalf("unsubscribe count after drain=%d, want 1", got)
	}
	if got := subs.removeCnt(); got != 1 || subs.lastRemovedUID() != uid {
		t.Fatalf("remove conn count=%d uid=%q, want 1/%s", got, subs.lastRemovedUID(), uid)
	}
}

func TestWSServerRemovesConnMappingOnlyOnLastConnection(t *testing.T) {
	hub := newWSHub()
	const uid = "01900000-0000-7000-8000-000000000103"
	subs := newLifecycleSubs()
	s := NewWSServer(testAuth{uid: uid}, subs, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	connA, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial A failed: %v", err)
	}
	connB, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		_ = connA.Close()
		t.Fatalf("dial B failed: %v", err)
	}
	defer connB.Close()
	waitUntil(t, 2*time.Second, func() bool { return len(hub.UserConns(uid)) == 2 }, "both conns not registered")

	_ = connA.Close()
	waitUntil(t, 2*time.Second, func() bool { return len(hub.UserConns(uid)) == 1 }, "conn A not removed")
	if got := subs.removeCnt(); got != 0 {
		t.Fatalf("last conn still alive, RemoveConn must not fire, got %d", got)
	}

	_ = connB.Close()
	waitUntil(t, 2*time.Second, func() bool { return len(hub.UserConns(uid)) == 0 }, "conn B not removed")
	waitUntil(t, 2*time.Second, func() bool { return subs.removeCnt() == 1 }, "RemoveConn not fired on last disconnect")
	if uidGot := subs.lastRemovedUID(); uidGot != uid {
		t.Fatalf("removed uid=%q, want %q", uidGot, uid)
	}
}

type blockingUnsubSubs struct {
	mu           sync.Mutex
	events       []string
	unsubEntered chan struct{}
	unsubRelease chan struct{}
	blockOnce    sync.Once
}

func (b *blockingUnsubSubs) Subscribe(_ context.Context, syms ...string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range syms {
		b.events = append(b.events, "sub:"+s)
	}
	return nil
}

func (b *blockingUnsubSubs) Unsubscribe(_ context.Context, syms ...string) error {
	b.blockOnce.Do(func() {
		close(b.unsubEntered)
		<-b.unsubRelease
	})
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range syms {
		b.events = append(b.events, "unsub:"+s)
	}
	return nil
}

func (b *blockingUnsubSubs) snapshot() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.events...)
}

func TestWSServerLastUnsubscribeRacesNewSubscriberSerially(t *testing.T) {
	hub := newWSHub()
	const uid = "01900000-0000-7000-8000-000000000104"
	const sym = "A_SHARE:600000"
	subs := &blockingUnsubSubs{
		events:       []string{},
		unsubEntered: make(chan struct{}),
		unsubRelease: make(chan struct{}),
	}
	s := NewWSServer(testAuth{uid: uid}, subs, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	connA, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial A failed: %v", err)
	}
	sendFrameAndSync(t, connA, `{"type":"sub","symbols":["A_SHARE:600000"]}`)
	waitUntil(t, 2*time.Second, func() bool {
		e := subs.snapshot()
		return len(e) == 1 && e[0] == "sub:"+sym
	}, "conn A subscribe not recorded")

	_ = connA.Close()
	select {
	case <-subs.unsubEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("conn A Unsubscribe did not start")
	}

	connB, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		close(subs.unsubRelease)
		t.Fatalf("dial B failed: %v", err)
	}
	defer connB.Close()
	if err := connB.WriteMessage(websocket.TextMessage, []byte(`{"type":"sub","symbols":["A_SHARE:600000"]}`)); err != nil {
		close(subs.unsubRelease)
		t.Fatalf("write B sub: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	close(subs.unsubRelease)

	waitUntil(t, 2*time.Second, func() bool {
		e := subs.snapshot()
		hasUnsub := false
		for _, ev := range e {
			if ev == "unsub:"+sym {
				hasUnsub = true
			}
		}
		return hasUnsub && len(e) >= 3 && e[len(e)-1] == "sub:"+sym
	}, "new subscriber Subscribe must win over old Unsubscribe")
	if got := hub.DispatchQuote(sym, wsproto.QuotePush{Symbol: sym, Last: 1}); got != 1 {
		t.Fatalf("new subscriber not routed after race: %d", got)
	}
	events := subs.snapshot()
	if events[0] != "sub:"+sym || events[len(events)-1] != "sub:"+sym {
		t.Fatalf("unexpected subscribe/unsubscribe order: %v", events)
	}
}

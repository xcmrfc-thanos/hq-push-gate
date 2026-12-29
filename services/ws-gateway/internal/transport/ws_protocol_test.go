package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/ws-gateway/internal/application"
)

func TestWSServerPingGetsPongFrame(t *testing.T) {
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000022"}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`)); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("did not receive pong frame: %v", err)
		}
		var m struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &m) == nil && m.Type == "pong" {
			return
		}
	}
}

func TestWSServerSubprotocolTokenEchoesProtocol(t *testing.T) {
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000023"}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	dialer := websocket.Dialer{Subprotocols: []string{"ok"}}
	conn, resp, err := dialer.Dial(wsBaseURL(srv), nil)
	if err != nil {
		t.Fatalf("subprotocol dial failed: %v", err)
	}
	defer conn.Close()
	if got := resp.Header.Get("Sec-WebSocket-Protocol"); got != "ok" {
		t.Fatalf("response Sec-WebSocket-Protocol=%q, want ok", got)
	}
	if got := conn.Subprotocol(); got != "ok" {
		t.Fatalf("negotiated subprotocol=%q, want ok", got)
	}
}

func TestWSServerUnsubKeepsSameInstanceRoutingForOtherConn(t *testing.T) {
	hub := newWSHub()
	subs := newRecordingSubs()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000024"}, subs, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	connA, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial A failed: %v", err)
	}
	defer connA.Close()
	connB, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial B failed: %v", err)
	}
	defer connB.Close()

	const sym = "A_SHARE:600000"
	subFrame := `{"type":"sub","symbols":["A_SHARE:600000"]}`
	sendFrameAndSync(t, connA, subFrame)
	sendFrameAndSync(t, connB, subFrame)

	if got := hub.DispatchQuote(sym, wsproto.QuotePush{Symbol: sym, Last: 10}); got != 2 {
		t.Fatalf("expect both conns routed, got %d", got)
	}
	if subs.unsubCount(sym) != 0 {
		t.Fatalf("unexpected unsubscribe before any unsub")
	}

	sendFrameAndSync(t, connA, `{"type":"unsub","symbols":["A_SHARE:600000"]}`)
	if got := hub.DispatchQuote(sym, wsproto.QuotePush{Symbol: sym, Last: 11}); got != 1 {
		t.Fatalf("expect conn B still routed after A unsub, got %d", got)
	}
	if subs.unsubCount(sym) != 0 {
		t.Fatalf("A unsub must not cut instance route, unsub calls=%d", subs.unsubCount(sym))
	}

	sendFrameAndSync(t, connB, `{"type":"unsub","symbols":["A_SHARE:600000"]}`)
	if got := hub.DispatchQuote(sym, wsproto.QuotePush{Symbol: sym, Last: 12}); got != 0 {
		t.Fatalf("expect no routing after all unsub, got %d", got)
	}
	if subs.unsubCount(sym) != 1 {
		t.Fatalf("expect exactly 1 unsubscribe after refcount zero, got %d", subs.unsubCount(sym))
	}
}

func TestWSServerQuoteNotStarvedByAlertAndKline(t *testing.T) {
	hub := newWSHub()
	uid := "01900000-0000-7000-8000-000000000025"
	s := NewWSServer(testAuth{uid: uid}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, fakeVip{plan: "vip1"}).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	var c *application.Conn
	waitUntil(t, 2*time.Second, func() bool {
		if cs := hub.UserConns(uid); len(cs) == 1 {
			c = cs[0]
			return true
		}
		return false
	}, "conn not registered in hub")
	const sym = "A_SHARE:600000"
	c.Quotes.Push(wsproto.QuotePush{Symbol: sym, Last: 10, TS: 1})

	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			select {
			case c.AlertCh <- wsproto.AlertPush{DeliveryID: "d", Symbol: sym}:
			default:
			}
			select {
			case c.KlineCh <- []byte(`{"type":"kline"}`):
			default:
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	defer close(stop)

	_ = conn.SetReadDeadline(time.Now().Add(4200 * time.Millisecond))
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("quote frame starved by alert/kline events: %v", err)
		}
		var m struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &m) == nil && m.Type == "quote" {
			return
		}
	}
}

type traceRecordingAcker struct {
	ch chan string
}

func (a *traceRecordingAcker) AckAsync(string, string) {}

func (a *traceRecordingAcker) AckAsyncWithTrace(_, _, traceID string) {
	select {
	case a.ch <- traceID:
	default:
	}
}

func TestWSServerAckCarriesRequestTraceparent(t *testing.T) {
	hub := newWSHub()
	aker := &traceRecordingAcker{ch: make(chan string, 1)}
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000105"}, testSubs{}, hub, aker, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(obs.TraceMiddleware(s))
	defer srv.Close()

	const traceID = "0123456789abcdef0123456789abcdef"
	header := http.Header{obs.TraceparentHeader: []string{obs.TraceparentValue(traceID)}}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), header)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()
	sendFrameAndSync(t, conn, `{"type":"ack","deliveryId":"d-trace"}`)
	select {
	case got := <-aker.ch:
		if got != traceID {
			t.Fatalf("ack traceID=%q, want %q", got, traceID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ack trace not forwarded to acker")
	}
}

func TestFrameRouterDispatchesUnknownTypeToErrorFrame(t *testing.T) {
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000106"}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"mystery"}`)); err != nil {
		t.Fatalf("write unknown frame: %v", err)
	}
	raw := readFrameUntil(t, conn, wsproto.TypeError)
	var errFrame struct {
		Type string            `json:"type"`
		Data wsproto.ErrorData `json:"data"`
	}
	if err := json.Unmarshal(raw, &errFrame); err != nil {
		t.Fatalf("decode error frame: %v", err)
	}
	if errFrame.Data.Code != 40001 {
		t.Fatalf("error code=%d, want 40001", errFrame.Data.Code)
	}
}

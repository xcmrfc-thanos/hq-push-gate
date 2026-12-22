package transport

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/services/ws-gateway/internal/application"
)

func readFrameUntil(t *testing.T, conn *websocket.Conn, typ string) []byte {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read while waiting %q: %v", typ, err)
		}
		var m struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &m) == nil && m.Type == typ {
			return data
		}
	}
}

func TestWSServerSubAckAndUnsubAck(t *testing.T) {
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000301"}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"sub","symbols":["A_SHARE:600000","A_SHARE:000001"]}`)); err != nil {
		t.Fatalf("write sub: %v", err)
	}
	raw := readFrameUntil(t, conn, "sub_ack")
	var ack struct {
		Type string `json:"type"`
		Data struct {
			Action string `json:"action"`
			Count  int    `json:"count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil {
		t.Fatalf("decode sub_ack: %v (%s)", err, raw)
	}
	if ack.Data.Action != "subscribe" || ack.Data.Count != 2 {
		t.Fatalf("sub_ack=%+v, want action=subscribe count=2", ack.Data)
	}

	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"unsub","symbols":["A_SHARE:600000"]}`)); err != nil {
		t.Fatalf("write unsub: %v", err)
	}
	raw = readFrameUntil(t, conn, "sub_ack")
	if err := json.Unmarshal(raw, &ack); err != nil {
		t.Fatalf("decode unsub ack: %v (%s)", err, raw)
	}
	if ack.Data.Action != "unsubscribe" || ack.Data.Count != 1 {
		t.Fatalf("unsub_ack=%+v, want action=unsubscribe count=1", ack.Data)
	}
}

func TestWSServerPingEchoesClientTSAndKeepsPlainPong(t *testing.T) {
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000302"}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	const clientTS = "1730000000123"
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping","data":{"client_ts":`+clientTS+`}}`)); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	raw := readFrameUntil(t, conn, "pong")
	var pong struct {
		Type string `json:"type"`
		Data struct {
			ClientTS json.RawMessage `json:"client_ts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &pong); err != nil {
		t.Fatalf("decode pong: %v (%s)", err, raw)
	}
	if string(pong.Data.ClientTS) != clientTS {
		t.Fatalf("pong client_ts=%s, want %s (raw=%s)", pong.Data.ClientTS, clientTS, raw)
	}

	// 无 data 的旧 ping 仍回 {"type":"pong"}。
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`)); err != nil {
		t.Fatalf("write plain ping: %v", err)
	}
	raw = readFrameUntil(t, conn, "pong")
	if string(raw) != `{"type":"pong"}` {
		t.Fatalf("plain pong=%s, want {\"type\":\"pong\"}", raw)
	}
}

func TestWSServerControlFramesPreserveOrder(t *testing.T) {
	hub := newWSHub()
	s := NewWSServer(testAuth{uid: "01900000-0000-7000-8000-000000000303"}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, nil).
		WithConnectionLimit(10, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	// 连续写 sub + ping：同连接控制帧必须按 enqueue 顺序先 sub_ack 后 pong。
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"sub","symbols":["A_SHARE:600000"]}`)); err != nil {
		t.Fatalf("write sub: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping","data":{"client_ts":42}}`)); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var types []string
	for len(types) < 2 {
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read control frames: %v", err)
		}
		var m struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &m) == nil {
			types = append(types, m.Type)
		}
	}
	if types[0] != "sub_ack" || types[1] != "pong" {
		t.Fatalf("control frame order=%v, want [sub_ack pong]", types)
	}
}

func TestWSServerPushLatencyMetrics(t *testing.T) {
	hub := newWSHub()
	obsCh := make(chan float64, 8)
	uid := "01900000-0000-7000-8000-000000000304"
	s := NewWSServer(testAuth{uid: uid}, testSubs{}, hub, testAcker{}, discardLogger(), 200, 20, fakeVip{plan: "vip1"}).
		WithConnectionLimit(10, nil).
		WithPushLatencyMetrics(func(ms float64) { obsCh <- ms })
	srv := httptest.NewServer(s)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	var c *application.Conn
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cs := hub.UserConns(uid); len(cs) == 1 {
			c = cs[0]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if c == nil {
		t.Fatal("conn not registered in hub")
	}
	now := time.Now().UnixMilli()
	c.Quotes.Push(wsproto.QuotePush{Symbol: "A_SHARE:600000", Last: 10, TS: now - 1_000_000})
	c.AlertCh <- wsproto.AlertPush{DeliveryID: "d-latency", Symbol: "A_SHARE:600000", TS: now - 2_000_000}

	// 读取 quote/alert 帧确保均已写出（顺序由写循环 select 决定，两帧都要读到）。
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	gotFrames := map[string]bool{}
	for len(gotFrames) < 2 {
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read quote/alert frames: %v", err)
		}
		var m struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &m) == nil && (m.Type == wsproto.TypeQuote || m.Type == wsproto.TypeAlert) {
			gotFrames[m.Type] = true
		}
	}
	var seenQuote, seenAlert bool
	for i := 0; i < 2; i++ {
		select {
		case ms := <-obsCh:
			if ms < 500_000 {
				t.Fatalf("unexpected latency sample=%v ms", ms)
			}
			if ms >= 1_500_000 {
				seenAlert = true
			} else {
				seenQuote = true
			}
		case <-time.After(5 * time.Second):
			t.Fatal("latency metric callback not invoked")
		}
	}
	if !seenQuote || !seenAlert {
		t.Fatalf("expected quote+alert latency observations, got quote=%v alert=%v", seenQuote, seenAlert)
	}
}

func TestWSServerObservePushLatencyIgnoresMissingTS(t *testing.T) {
	called := 0
	s := &WSServer{onPushLatency: func(float64) { called++ }}
	s.observePushLatency(0)
	s.observePushLatency(-1)
	if called != 0 {
		t.Fatalf("invalid timestamps must not be observed, called=%d", called)
	}
	// 未来时间戳（时钟偏移）按 0 截断，不产生负值。
	var got float64 = -1
	s.onPushLatency = func(ms float64) { got = ms }
	s.observePushLatency(time.Now().Add(time.Hour).UnixMilli())
	if got != 0 {
		t.Fatalf("future ts latency=%v, want 0", got)
	}
}

package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/packages/contract/wsproto"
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
		t.Fatalf("accepted concurrent conns=%d, want exactly %d (concurrent build must not bypass per-user cap)", len(accepted), maxPerUser)
	}
	if got429 != attempts-maxPerUser || rejected.Load() != int32(attempts-maxPerUser) {
		for _, c := range accepted {
			_ = c.Close()
		}
		t.Fatalf("429=%d rejectedCallback=%d, want %d", got429, rejected.Load(), attempts-maxPerUser)
	}

	// 断开后名额必须释放，可重新建立 maxPerUser 条连接。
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
		t.Fatalf("reopened conns after close=%d, want %d (slots must be released on disconnect)", len(reopened), maxPerUser)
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

	// 鉴权通过但非 WebSocket Upgrade 请求（gorilla 拒绝握手）：预占名额必须释放。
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

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if subs.connMarkCount(uid) == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("MarkConn not called on connect: count=%d", subs.connMarkCount(uid))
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

type fakeVip struct{ plan string }

func (f fakeVip) PlanType(context.Context, string) (string, bool) { return f.plan, true }

func wsBaseURL(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// sendFrameAndSync 发送一帧并追加 ping，读至收到应用层 pong 确保服务端已处理前一帧。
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

	// 帧速率上限 1/s：连续两帧触发踢人
	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`))
	time.Sleep(5 * time.Millisecond)
	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`))

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.ActiveConns() == 0 && hub.Count() == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("rate-limit kicked conn did not clean up: active=%d hub=%d", s.ActiveConns(), hub.Count())
}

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

	// 连接 A 退订：同实例连接 B 仍在订阅，不得退订 Redis 路由
	sendFrameAndSync(t, connA, `{"type":"unsub","symbols":["A_SHARE:600000"]}`)
	if got := hub.DispatchQuote(sym, wsproto.QuotePush{Symbol: sym, Last: 11}); got != 1 {
		t.Fatalf("expect conn B still routed after A unsub, got %d", got)
	}
	if subs.unsubCount(sym) != 0 {
		t.Fatalf("A unsub must not cut instance route, unsub calls=%d", subs.unsubCount(sym))
	}

	// 连接 B 退订后引用计数归零，才退订 Redis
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

	// vip1 quote 周期 3s：持续高频告警/K线期间行情帧仍必须按周期到达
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

package application

import (
	"strconv"
	"sync"
	"testing"

	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/services/ws-gateway/internal/domain"
)

// newDispatchConn 反向索引分发测试用的完整连接（复用 reconciler_test 的构造器补齐通道）。
func newDispatchConn(uid string) *Conn {
	c := newTestConn(uid, domain.PlanFree)
	c.Subs = domain.NewSubs(200)
	c.Quotes = domain.NewQuoteBuffer()
	c.KlineCh = make(chan []byte, 4)
	c.AlertCh = make(chan wsproto.AlertPush, 16)
	c.SysCh = make(chan wsproto.SysData, 8)
	c.Done = make(chan struct{})
	return c
}

// link 模拟 serveConn 的订阅路径：Subs 接纳 + 反向索引登记（键与 Subs 精确一致）。
func link(h *Hub, c *Conn, symKeys ...string) {
	var added []string
	for _, k := range symKeys {
		if c.Subs.Has(k) {
			continue
		}
		if !c.Subs.Add(k) {
			break
		}
		added = append(added, k)
	}
	if len(added) > 0 {
		h.LinkSym(c, added...)
	}
}

func symSet(h *Hub) map[string]bool {
	out := make(map[string]bool)
	for _, k := range h.Symbols() {
		out[k] = true
	}
	return out
}

func TestDispatchQuoteHitsIndexedOnly(t *testing.T) {
	h := newTestHub()
	a, b := newDispatchConn("01900000-0000-7000-8000-000000000001"), newDispatchConn("01900000-0000-7000-8000-000000000002")
	h.Register(a)
	h.Register(b)
	link(h, a, "m:600000")
	link(h, b, "m:000001")

	if n := h.DispatchQuote("m:600000", wsproto.QuotePush{Symbol: "m:600000", Last: 10}); n != 1 {
		t.Fatalf("expect 1 hit, got %d", n)
	}
	if got := a.Quotes.Drain(); len(got) != 1 || got[0].Symbol != "m:600000" {
		t.Fatalf("expect a buffered 600000, got %+v", got)
	}
	if got := b.Quotes.Drain(); len(got) != 0 {
		t.Fatalf("expect b untouched, got %+v", got)
	}
}

func TestUnlinkRemovesDispatchTarget(t *testing.T) {
	h := newTestHub()
	a := newDispatchConn("01900000-0000-7000-8000-000000000001")
	h.Register(a)
	link(h, a, "m:600000")
	a.Subs.Remove("m:600000")
	h.UnlinkSym(a, "m:600000")
	if n := h.DispatchQuote("m:600000", wsproto.QuotePush{Symbol: "m:600000"}); n != 0 {
		t.Fatalf("expect 0 after unlink, got %d", n)
	}
	if _, ok := symSet(h)["m:600000"]; ok {
		t.Fatal("expect symbol removed from index keys")
	}
	h.UnlinkSym(a, "m:600000") // 幂等：二次摘除不 panic
}

func TestUnregisterCleansIndex(t *testing.T) {
	h := newTestHub()
	a := newDispatchConn("01900000-0000-7000-8000-000000000001")
	h.Register(a)
	link(h, a, "m:300750")
	h.Unregister(a)
	if n := h.DispatchQuote("m:300750", wsproto.QuotePush{Symbol: "m:300750"}); n != 0 {
		t.Fatalf("expect 0 after unregister, got %d", n)
	}
	if syms := h.Symbols(); len(syms) != 0 {
		t.Fatalf("expect empty symbols, got %v", syms)
	}
}

func TestDeliverAlertBroadcastsToAllUserConns(t *testing.T) {
	h := newTestHub()
	uid := "01900000-0000-7000-8000-000000000009"
	a, b := newDispatchConn(uid), newDispatchConn(uid)
	h.Register(a)
	h.Register(b)
	if !h.DeliverAlert(uid, wsproto.AlertPush{DeliveryID: "d1"}) {
		t.Fatal("expect delivered")
	}
	for i, c := range []*Conn{a, b} {
		select {
		case got := <-c.AlertCh:
			if got.DeliveryID != "d1" {
				t.Fatalf("conn %d got %+v", i, got)
			}
		default:
			t.Fatalf("conn %d did not receive alert", i)
		}
	}
}

func TestDeliverAlertSkipsFullConnAndTriesOthers(t *testing.T) {
	h := newTestHub()
	uid := "01900000-0000-7000-8000-000000000010"
	full, ok := newDispatchConn(uid), newDispatchConn(uid)
	full.AlertCh = make(chan wsproto.AlertPush, 1) // 预填满
	full.AlertCh <- wsproto.AlertPush{DeliveryID: "old"}
	h.Register(full)
	h.Register(ok)
	if !h.DeliverAlert(uid, wsproto.AlertPush{DeliveryID: "new"}) {
		t.Fatal("expect delivery via second conn")
	}
	select {
	case got := <-ok.AlertCh:
		if got.DeliveryID != "new" {
			t.Fatalf("got %+v", got)
		}
	default:
		t.Fatal("second conn did not receive alert")
	}
}

func TestDispatchKlineRequiresSymbolAndPeriod(t *testing.T) {
	h := newTestHub()
	a := newDispatchConn("01900000-0000-7000-8000-000000000001")
	h.Register(a)
	link(h, a, "m:600000")
	a.KlineSubs.Add("1")

	frame1, err := wsproto.Encode(wsproto.TypeKline, wsproto.KlinePush{Symbol: "m:600000", Period: 1})
	if err != nil {
		t.Fatalf("encode kline: %v", err)
	}
	frame5, err := wsproto.Encode(wsproto.TypeKline, wsproto.KlinePush{Symbol: "m:600000", Period: 5})
	if err != nil {
		t.Fatalf("encode kline: %v", err)
	}
	if n := h.DispatchKlineFrame("m:600000", 1, frame1); n != 1 {
		t.Fatalf("expect 1 kline hit, got %d", n)
	}
	if n := h.DispatchKlineFrame("m:600000", 5, frame5); n != 0 {
		t.Fatalf("expect 0 for unsubscribed period, got %d", n)
	}
	if n := h.DispatchKlineFrame("m:000001", 1, frame1); n != 0 {
		t.Fatalf("expect 0 for unsubscribed symbol, got %d", n)
	}
}

func TestSymbolsReflectsIndexKeys(t *testing.T) {
	h := newTestHub()
	a, b := newDispatchConn("01900000-0000-7000-8000-000000000001"), newDispatchConn("01900000-0000-7000-8000-000000000002")
	h.Register(a)
	h.Register(b)
	link(h, a, "m:600000")
	link(h, b, "m:600000", "m:000001") // 多连接同 symbol：索引键去重

	set := symSet(h)
	if len(set) != 2 || !set["m:600000"] || !set["m:000001"] {
		t.Fatalf("expect {m:600000, m:000001}, got %v", set)
	}
}

func TestSubsLimitPartialThenStop(t *testing.T) {
	h := newTestHub()
	a := newDispatchConn("01900000-0000-7000-8000-000000000001")
	a.Subs = domain.NewSubs(2) // 收紧上限验证部分接纳
	h.Register(a)

	link(h, a, "m:1", "m:2", "m:3") // 第 3 个超限：仅前 2 个入索引
	set := symSet(h)
	if len(set) != 2 || set["m:3"] {
		t.Fatalf("expect partial accept {m:1, m:2}, got %v", set)
	}
	if n := h.DispatchQuote("m:3", wsproto.QuotePush{Symbol: "m:3"}); n != 0 {
		t.Fatalf("expect over-limit symbol not dispatched, got %d", n)
	}
}

func TestDispatchKlineDeliversPreencodedFrame(t *testing.T) {
	h := newTestHub()
	a, b := newDispatchConn("01900000-0000-7000-8000-000000000041"), newDispatchConn("01900000-0000-7000-8000-000000000042")
	h.Register(a)
	h.Register(b)
	link(h, a, "m:600000")
	link(h, b, "m:600000")
	a.KlineSubs.Add("1")
	b.KlineSubs.Add("1")

	frame := []byte(`{"type":"kline","data":{"symbol":"m:600000","period":1}}`)
	if n := h.DispatchKlineFrame("m:600000", 1, frame); n != 2 {
		t.Fatalf("expect 2 kline hits, got %d", n)
	}
	for i, c := range []*Conn{a, b} {
		select {
		case got := <-c.KlineCh:
			if string(got) != string(frame) {
				t.Fatalf("conn %d frame=%s, want %s", i, got, frame)
			}
		default:
			t.Fatalf("conn %d did not receive preencoded kline frame", i)
		}
	}
}

func TestHubCountAndShardsUnderConcurrency(t *testing.T) {
	h := newTestHub()
	const n = 256
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			uid := "u-" + strconv.Itoa(i%37)
			c := newDispatchConn(uid)
			h.Register(c)
			link(h, c, "m:600000", "m:000001")
			h.DispatchQuote("m:600000", wsproto.QuotePush{Symbol: "m:600000", Last: float64(i)})
			_ = h.UserIDs()
			_ = h.Symbols()
			_ = h.UserConns(uid)
			h.Unregister(c)
		}(i)
	}
	wg.Wait()
	if got := h.Count(); got != 0 {
		t.Fatalf("count after concurrent register/unregister=%d, want 0", got)
	}
	if got := len(h.Symbols()); got != 0 {
		t.Fatalf("symbols after concurrent cleanup=%d, want 0", got)
	}
}

func TestLinkUnlinkReturnRefCountTransitions(t *testing.T) {
	h := newTestHub()
	a, b := newDispatchConn("01900000-0000-7000-8000-000000000031"), newDispatchConn("01900000-0000-7000-8000-000000000032")
	h.Register(a)
	h.Register(b)

	if added := h.LinkSym(a, "m:600000"); len(added) != 1 || added[0] != "m:600000" {
		t.Fatalf("first link should report 0->1 added, got %v", added)
	}
	if added := h.LinkSym(b, "m:600000"); len(added) != 0 {
		t.Fatalf("second link on same instance must not report added, got %v", added)
	}
	if removed := h.UnlinkSym(a, "m:600000"); len(removed) != 0 {
		t.Fatalf("unlink with remaining conn must not report removed, got %v", removed)
	}
	if removed := h.UnlinkSym(b, "m:600000"); len(removed) != 1 || removed[0] != "m:600000" {
		t.Fatalf("last unlink should report removed, got %v", removed)
	}

	// Unregister 返回引用计数归零的 symbol
	a.Subs.Add("m:000001")
	if added := h.LinkSym(a, "m:000001"); len(added) != 1 {
		t.Fatalf("link expected added, got %v", added)
	}
	if removed := h.Unregister(a); len(removed) != 1 || removed[0] != "m:000001" {
		t.Fatalf("unregister should report removed symbol, got %v", removed)
	}
}

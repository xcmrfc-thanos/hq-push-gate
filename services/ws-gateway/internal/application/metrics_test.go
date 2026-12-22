package application

import (
	"testing"

	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/services/ws-gateway/internal/domain"
)

func TestHubSlowConsumerDropMetrics(t *testing.T) {
	type drop struct{ tier, msgType string }
	var got []drop
	h := newTestHub().WithSlowConsumerMetrics(func(tier, msgType string) {
		got = append(got, drop{tier, msgType})
	})

	// free 连接 KlineCh 队列满 -> free/kline 计数
	free := newDispatchConn("01900000-0000-7000-8000-000000000201")
	free.KlineCh = make(chan []byte, 1)
	free.KlineCh <- []byte("full")
	if !free.KlineSubs.Add("1") {
		t.Fatal("add kline period failed")
	}
	h.Register(free)
	link(h, free, "A_SHARE:600000")
	if n := h.DispatchKlineFrame("A_SHARE:600000", 1, []byte(`{"type":"kline"}`)); n != 0 {
		t.Fatalf("full kline queue should drop, delivered=%d", n)
	}

	// vip 连接 AlertCh 队列满 -> vip/alert 计数
	vip := newDispatchConn("01900000-0000-7000-8000-000000000202")
	vip.Ent.Store(domain.NewEntitlement("vip2"))
	vip.AlertCh = make(chan wsproto.AlertPush, 1)
	vip.AlertCh <- wsproto.AlertPush{DeliveryID: "full"}
	h.Register(vip)
	if h.DeliverAlert("01900000-0000-7000-8000-000000000202", wsproto.AlertPush{DeliveryID: "new"}) {
		t.Fatal("full alert queue should drop and return false")
	}

	if len(got) != 2 {
		t.Fatalf("slow drop records=%v, want 2", got)
	}
	if got[0] != (drop{"free", "kline"}) {
		t.Fatalf("first drop=%+v, want free/kline", got[0])
	}
	if got[1] != (drop{"vip", "alert"}) {
		t.Fatalf("second drop=%+v, want vip/alert", got[1])
	}
}

func TestHubNoSlowDropMetricWhenDelivered(t *testing.T) {
	drops := 0
	h := newTestHub().WithSlowConsumerMetrics(func(string, string) { drops++ })
	c := newDispatchConn("01900000-0000-7000-8000-000000000203")
	h.Register(c)

	if h.DeliverAlert(c.UserID, wsproto.AlertPush{DeliveryID: "ok"}) != true {
		t.Fatal("alert should be delivered")
	}
	select {
	case <-c.AlertCh:
	default:
		t.Fatal("alert not enqueued")
	}
	if drops != 0 {
		t.Fatalf("unexpected slow drop count=%d", drops)
	}
}

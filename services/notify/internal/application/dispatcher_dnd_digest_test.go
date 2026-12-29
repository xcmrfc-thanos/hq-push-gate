package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

func counterValue(t *testing.T, c interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	var m dto.Metric
	if err := c.Write(&m); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	return m.GetCounter().GetValue()
}

type signalSender struct {
	name   string
	mu     sync.Mutex
	msgs   []string
	sent   chan string
	failed error
}

func (s *signalSender) Name() string { return s.name }
func (s *signalSender) Send(_ context.Context, msg channel.OutboundMessage) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed != nil {
		return "", s.failed
	}
	s.msgs = append(s.msgs, msg.Body)
	select {
	case s.sent <- msg.Body:
	default:
	}
	return s.name + "-ok", nil
}
func (s *signalSender) messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.msgs))
	copy(out, s.msgs)
	return out
}
func (s *signalSender) setErr(err error) {
	s.mu.Lock()
	s.failed = err
	s.mu.Unlock()
}

func TestDispatchUserQuietHoursSkipsAllExternalChannels(t *testing.T) {
	m := obs.NewMetrics()
	store := &fakeDispatchStore{
		vip: &VipRow{
			PlanType: "vip1", ChannelDefault: "sms", AllowSMS: true,
			QuietHoursJSON: `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`,
		},
		email: "u@example.com", phone: "13800138000",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-1", UserID: "u", EndpointType: "feishu", URL: "https://open.feishu.cn/hook/a",
		}},
	}
	mail, sms, dd, feishu := &fakeChSender{name: "mail"}, &fakeChSender{name: "sms"}, &fakeChSender{name: "dingtalk"}, &fakeChSender{name: "feishu"}
	d := NewDispatcher(store, testRegistry(mail, sms, dd, feishu, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{MajorPct: 9.8},
		obs.NewLogger("test"), m).
		WithClock(func() time.Time {
			return time.Date(2026, 12, 15, 23, 30, 0, 0, time.UTC)
		})
	d.Dispatch(context.Background(), delivery(), "rule-1", "sms", `["ep-1"]`)
	if mail.n != 0 || sms.n != 0 || dd.n != 0 || feishu.n != 0 || len(store.logs) != 0 {
		t.Fatalf("quiet hours must skip all external channels, mail=%d sms=%d feishu=%d logs=%d", mail.n, sms.n, feishu.n, len(store.logs))
	}
	if got := counterValue(t, d.skippedQuietHours.WithLabelValues("user")); got != 1 {
		t.Fatalf("notify_skipped_quiet_hours_total{scope=user} = %v, want 1", got)
	}
}

func TestDispatchEndpointQuietHoursSkipsEndpointAndFallbackMail(t *testing.T) {
	m := obs.NewMetrics()
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-q", UserID: "u", EndpointType: "feishu", URL: "https://open.feishu.cn/hook/a",
			QuietHoursJSON: `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`,
		}},
	}
	mail, feishu := &fakeChSender{name: "mail"}, &fakeChSender{name: "feishu"}
	d := NewDispatcher(store, testRegistry(mail, nil, nil, feishu, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{},
		obs.NewLogger("test"), m).
		WithClock(func() time.Time {
			return time.Date(2026, 12, 15, 23, 30, 0, 0, time.FixedZone("CST", 8*3600))
		})
	d.Dispatch(context.Background(), delivery(), "rule-1", "webhook", `["ep-q"]`)
	if feishu.n != 0 || mail.n != 0 {
		t.Fatalf("quiet endpoint must skip endpoint and fallback mail, feishu=%d mail=%d", feishu.n, mail.n)
	}
	if got := counterValue(t, d.skippedQuietHours.WithLabelValues("endpoint")); got != 1 {
		t.Fatalf("notify_skipped_quiet_hours_total{scope=endpoint} = %v, want 1", got)
	}
}

func TestDigestAggregatesMultipleAlertsIntoSingleMarkdownCard(t *testing.T) {
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-digest", UserID: "u", EndpointType: "feishu",
			URL: "https://open.feishu.cn/hook/a", BatchWindowSec: 60,
		}},
	}
	mail, feishu := &fakeChSender{name: "mail"}, &fakeChSender{name: "feishu"}
	d := NewDispatcher(store, testRegistry(mail, nil, nil, feishu, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{},
		obs.NewLogger("test"), obs.NewMetrics())
	for i := 1; i <= 3; i++ {
		ev := delivery()
		ev.EventId = fmt.Sprintf("evt-digest-%d", i)
		ev.Symbol = fmt.Sprintf("60000%d", i)
		ev.Title = fmt.Sprintf("告警 %d", i)
		d.Dispatch(context.Background(), ev, "rule-1", "webhook", `["ep-digest"]`)
	}
	if feishu.n != 0 || mail.n != 0 {
		t.Fatalf("digest should batch without duplicate mail: feishu=%d mail=%d", feishu.n, mail.n)
	}
	d.FlushDigest()
	if feishu.n != 1 || !strings.Contains(feishu.msgs[0].Body, "行情告警汇总（3 条）") {
		t.Fatalf("digest flush mismatch: n=%d msgs=%+v", feishu.n, feishu.msgs)
	}
	d.FlushDigest()
	if feishu.n != 1 {
		t.Fatalf("second flush must not resend, got %d", feishu.n)
	}
}

func TestDigestFlushesAtCapAndWindowExpiryAndShutdownDrain(t *testing.T) {
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-cap", UserID: "u", EndpointType: "feishu",
			URL: "https://open.feishu.cn/hook/a", BatchWindowSec: 60,
		}},
	}
	feishu := &fakeChSender{name: "feishu"}
	d := NewDispatcher(store, testRegistry(&fakeChSender{name: "mail"}, nil, nil, feishu, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	for i := 0; i < 50; i++ {
		ev := delivery()
		ev.EventId = fmt.Sprintf("evt-cap-%d", i)
		d.Dispatch(context.Background(), ev, "rule-1", "webhook", `["ep-cap"]`)
	}
	if feishu.n != 1 || !strings.Contains(feishu.msgs[0].Body, "行情告警汇总（50 条）") {
		t.Fatalf("50th item must trigger immediate cap flush, n=%d", feishu.n)
	}

	b := &digestBucket{
		userID: "u-1", endpointID: "ep-1",
		items: []DigestItem{
			{EventID: "e1", RuleID: "r1", Market: "A_SHARE", Symbol: "600000", Title: "t1", TriggerTs: 1000},
			{EventID: "e2", RuleID: "r1", Market: "A_SHARE", Symbol: "600001", Title: "t2", TriggerTs: 2000},
		},
	}
	raw, err := json.Marshal(digestWebhookPayload(b, "digest:ep-1:1000:2"))
	if err != nil || !strings.Contains(string(raw), `"eventType":"alarm_digest"`) {
		t.Fatalf("unexpected digest payload: %s err=%v", raw, err)
	}

	store2 := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-shut", UserID: "u", EndpointType: "feishu",
			URL: "https://open.feishu.cn/hook/a", BatchWindowSec: 60,
		}},
	}
	sig := &signalSender{name: "feishu", sent: make(chan string, 4)}
	d2 := NewDispatcher(store2, testRegistry(&fakeChSender{name: "mail"}, nil, nil, sig, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	ctx, cancel := context.WithCancel(context.Background())
	d2.Start(ctx, 2, 16)
	for i := 1; i <= 3; i++ {
		ev := delivery()
		ev.EventId = fmt.Sprintf("evt-shut-%d", i)
		d2.DispatchAsync(context.Background(), ev, "rule-1", "webhook", `["ep-shut"]`)
	}
	cancel()
	d2.Wait()
	if got := len(sig.messages()); got != 1 || !strings.Contains(sig.messages()[0], "行情告警汇总（3 条）") {
		t.Fatalf("shutdown drain must flush 3 items in 1 digest: %v", sig.messages())
	}
}

package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/channel"
)

func counterValue(t *testing.T, c interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	var m dto.Metric
	if err := c.Write(&m); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	return m.GetCounter().GetValue()
}

func TestQuietHoursCrossMidnightAndTimezone(t *testing.T) {
	raw := `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load loc: %v", err)
	}
	cases := []struct {
		name string
		at   time.Time
		want bool
	}{
		{"before start", time.Date(2026, 12, 15, 21, 59, 0, 0, loc), false},
		{"start inclusive", time.Date(2026, 12, 15, 22, 0, 0, 0, loc), true},
		{"midnight crossing active", time.Date(2026, 12, 16, 0, 30, 0, 0, loc), true},
		{"before end active", time.Date(2026, 12, 16, 7, 59, 0, 0, loc), true},
		{"end exclusive", time.Date(2026, 12, 16, 8, 0, 0, 0, loc), false},
		{"same instant UTC converted to CST active", time.Date(2026, 12, 15, 15, 30, 0, 0, time.UTC), true},
		{"same instant UTC converted to CST inactive", time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC), false},
	}
	for _, c := range cases {
		if got := InQuietHours(raw, c.at); got != c.want {
			t.Fatalf("%s: InQuietHours=%v, want %v", c.name, got, c.want)
		}
	}
	if InQuietHours("", time.Now()) || InQuietHours("null", time.Now()) {
		t.Fatal("empty/null quiet hours must be disabled")
	}
	sameDay := `{"start":"12:00","end":"14:00","tz":"UTC"}`
	if !InQuietHours(sameDay, time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("same-day window start inclusive should be quiet")
	}
	if InQuietHours(sameDay, time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)) {
		t.Fatal("same-day window end should be exclusive")
	}
	if InQuietHours(`{"start":"bad","end":"08:00","tz":"UTC"}`, time.Now()) {
		t.Fatal("malformed quiet hours must not silence notifications")
	}
}

func TestDispatchUserQuietHoursSkipsExternalButKeepsInboxSemantics(t *testing.T) {
	m := obs.NewMetrics()
	store := &fakeDispatchStore{
		vip: &VipRow{
			PlanType: "vip1", ChannelDefault: "sms", AllowSMS: true,
			QuietHoursJSON: `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`,
		},
		email: "u@example.com", phone: "13800138000",
		developer: &DeveloperRow{PushMode: "webhook", HookURL: "https://dev.example.com/hook", AppSecret: "s"},
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-1", UserID: "u", EndpointType: "feishu", URL: "https://open.feishu.cn/hook/a",
		}},
	}
	mail := &fakeChSender{name: "mail"}
	sms := &fakeChSender{name: "sms"}
	dd := &fakeChSender{name: "dd"}
	feishu := &fakeChSender{name: "feishu"}
	d := NewDispatcher(store, mail, sms, dd, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{MajorPct: 9.8},
		obs.NewLogger("test"), m).
		WithClock(func() time.Time {
			return time.Date(2026, 12, 15, 23, 30, 0, 0, time.UTC) // 07:30 CST next day? no 23:30 UTC=07:30 CST active
		})
	d.DispatchWithEndpoints(context.Background(), delivery(), "rule-1", "sms", `["ep-1"]`)
	if mail.n != 0 || sms.n != 0 || dd.n != 0 || feishu.n != 0 {
		t.Fatalf("quiet hours must skip all external channels, got mail=%d sms=%d dd=%d feishu=%d",
			mail.n, sms.n, dd.n, feishu.n)
	}
	if len(store.logs) != 0 {
		t.Fatalf("quiet hours must not write external send logs, got %+v", store.logs)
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
	mail := &fakeChSender{name: "mail"}
	feishu := &fakeChSender{name: "feishu"}
	d := NewDispatcher(store, mail, nil, nil, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{},
		obs.NewLogger("test"), m).
		WithClock(func() time.Time {
			return time.Date(2026, 12, 15, 23, 30, 0, 0, time.FixedZone("CST", 8*3600))
		})
	d.DispatchWithEndpoints(context.Background(), delivery(), "rule-1", "webhook", `["ep-q"]`)
	if feishu.n != 0 {
		t.Fatalf("endpoint quiet hours should skip endpoint, got %d sends", feishu.n)
	}
	if mail.n != 0 {
		t.Fatalf("quiet endpoint must not fall back to mail, got %d sends", mail.n)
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
	mail := &fakeChSender{name: "mail"}
	feishu := &fakeChSender{name: "feishu"}
	d := NewDispatcher(store, mail, nil, nil, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{},
		obs.NewLogger("test"), obs.NewMetrics())
	for i := 1; i <= 3; i++ {
		ev := delivery()
		ev.EventId = fmt.Sprintf("evt-digest-%d", i)
		ev.Symbol = fmt.Sprintf("60000%d", i)
		ev.Title = fmt.Sprintf("告警 %d", i)
		d.DispatchWithEndpoints(context.Background(), ev, "rule-1", "webhook", `["ep-digest"]`)
	}
	if feishu.n != 0 {
		t.Fatalf("digest should wait for window/flush, got %d sends before flush", feishu.n)
	}
	d.FlushDigest()
	if feishu.n != 1 {
		t.Fatalf("digest merge should send exactly 1 card, got %d", feishu.n)
	}
	body := feishu.msgs[0].Body
	if !strings.Contains(body, "行情告警汇总（3 条）") {
		t.Fatalf("digest markdown header missing: %q", body)
	}
	for _, want := range []string{"600001", "600002", "600003", "告警 1", "告警 2", "告警 3"} {
		if !strings.Contains(body, want) {
			t.Fatalf("digest body missing %q: %s", want, body)
		}
	}
	if !strings.Contains(body, "- [") {
		t.Fatalf("digest body should be a markdown list: %q", body)
	}
	d.FlushDigest()
	if feishu.n != 1 {
		t.Fatalf("second flush must not resend, got %d", feishu.n)
	}
	digestLogs := 0
	for _, l := range store.logs {
		if l.Channel == "feishu" {
			digestLogs++
			if !strings.HasPrefix(l.EventID, "digest:") {
				t.Fatalf("digest send log event id = %q", l.EventID)
			}
		}
	}
	if digestLogs != 1 {
		t.Fatalf("want 1 feishu digest send log, got %d", digestLogs)
	}
}

func TestDigestFlushesImmediatelyAtFiftyItems(t *testing.T) {
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-cap", UserID: "u", EndpointType: "feishu",
			URL: "https://open.feishu.cn/hook/a", BatchWindowSec: 60,
		}},
	}
	feishu := &fakeChSender{name: "feishu"}
	d := NewDispatcher(store, &fakeChSender{name: "mail"}, nil, nil, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{},
		obs.NewLogger("test"), obs.NewMetrics())
	for i := 0; i < 49; i++ {
		ev := delivery()
		ev.EventId = fmt.Sprintf("evt-cap-%d", i)
		d.DispatchWithEndpoints(context.Background(), ev, "rule-1", "webhook", `["ep-cap"]`)
	}
	if feishu.n != 0 {
		t.Fatalf("49 items should still wait, got %d sends", feishu.n)
	}
	ev := delivery()
	ev.EventId = "evt-cap-50"
	d.DispatchWithEndpoints(context.Background(), ev, "rule-1", "webhook", `["ep-cap"]`)
	if feishu.n != 1 {
		t.Fatalf("50th item must trigger immediate flush, got %d sends", feishu.n)
	}
	if !strings.Contains(feishu.msgs[0].Body, "行情告警汇总（50 条）") {
		t.Fatalf("cap flush body wrong: %q", feishu.msgs[0].Body)
	}
	d.FlushDigest()
	if feishu.n != 1 {
		t.Fatalf("flush after cap must not resend, got %d", feishu.n)
	}
}

func TestDigestFlushesWhenWindowExpires(t *testing.T) {
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-timer", UserID: "u", EndpointType: "feishu",
			URL: "https://open.feishu.cn/hook/a", BatchWindowSec: 1,
		}},
	}
	feishu := &signalSender{name: "feishu", sent: make(chan string, 4)}
	d := NewDispatcher(store, &fakeChSender{name: "mail"}, nil, nil, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{},
		obs.NewLogger("test"), obs.NewMetrics())
	d.DispatchWithEndpoints(context.Background(), delivery(), "rule-1", "webhook", `["ep-timer"]`)
	select {
	case body := <-feishu.sent:
		if !strings.Contains(body, "行情告警汇总（1 条）") {
			t.Fatalf("timer flush body = %q", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("digest window expiry did not flush")
	}
	d.FlushDigest()
}

func TestDigestWebhookPayloadContainsItemsArray(t *testing.T) {
	b := &digestBucket{
		userID: "u-1", endpointID: "ep-1",
		items: []DigestItem{
			{EventID: "e1", RuleID: "r1", Market: "A_SHARE", Symbol: "600000", Title: "t1", TriggerTs: 1000},
			{EventID: "e2", RuleID: "r1", Market: "A_SHARE", Symbol: "600001", Title: "t2", TriggerTs: 2000},
		},
	}
	p := digestWebhookPayload(b, "digest:ep-1:1000:2")
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	var decoded struct {
		EventType string            `json:"eventType"`
		Count     int               `json:"count"`
		Items     []json.RawMessage `json:"items"`
		RawItems  []map[string]any  `json:"-"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if decoded.EventType != "alarm_digest" || decoded.Count != 2 || len(decoded.Items) != 2 {
		t.Fatalf("unexpected digest webhook payload: %s", raw)
	}
}

func TestDispatcherShutdownDrainFlushesDigestZeroDrop(t *testing.T) {
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-shut", UserID: "u", EndpointType: "feishu",
			URL: "https://open.feishu.cn/hook/a", BatchWindowSec: 60,
		}},
	}
	feishu := &signalSender{name: "feishu", sent: make(chan string, 4)}
	mail := &signalSender{name: "mail", sent: make(chan string, 16)}
	d := NewDispatcher(store, mail, nil, nil, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{},
		obs.NewLogger("test"), obs.NewMetrics())
	ctx, cancel := context.WithCancel(context.Background())
	d.Start(ctx, 2, 16)
	for i := 1; i <= 3; i++ {
		ev := delivery()
		ev.EventId = fmt.Sprintf("evt-shut-%d", i)
		ev.Symbol = fmt.Sprintf("60000%d", i)
		d.DispatchAsyncWithEndpoints(context.Background(), ev, "rule-1", "webhook", `["ep-shut"]`)
	}
	cancel()
	d.Wait()
	if got := len(feishu.messages()); got != 1 {
		t.Fatalf("shutdown drain must force flush exactly 1 digest, got %d", got)
	}
	if !strings.Contains(feishu.messages()[0], "行情告警汇总（3 条）") {
		t.Fatalf("shutdown digest dropped items: %q", feishu.messages()[0])
	}
	if got := len(mail.messages()); got != 3 {
		t.Fatalf("drain should process all 3 mail backups, got %d", got)
	}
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

type healthFailure struct {
	endpointID string
	consec     int
	degraded   bool
}

type healthFakeStore struct {
	*fakeDispatchStore
	mu        sync.Mutex
	successes []string
	failures  []healthFailure
}

func (h *healthFakeStore) RecordEndpointSuccess(_ context.Context, endpointID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.successes = append(h.successes, endpointID)
	return nil
}
func (h *healthFakeStore) RecordEndpointFailure(_ context.Context, endpointID string, consecutive int, degraded bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failures = append(h.failures, healthFailure{endpointID: endpointID, consec: consecutive, degraded: degraded})
	return nil
}
func (h *healthFakeStore) snapshot() ([]string, []healthFailure) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.successes...), append([]healthFailure(nil), h.failures...)
}

func TestEndpointHealthDegradesAfterTenFailuresAndHealsOnSuccess(t *testing.T) {
	m := obs.NewMetrics()
	store := &healthFakeStore{fakeDispatchStore: &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-health", UserID: "u", EndpointType: "feishu",
			URL: "https://open.feishu.cn/hook/a",
		}},
	}}
	feishu := &signalSender{name: "feishu", sent: make(chan string, 1), failed: channel.ErrChannelUnavailable}
	d := NewDispatcher(store, &fakeChSender{name: "mail"}, nil, nil, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{},
		obs.NewLogger("test"), m)
	for i := 0; i < endpointDegradeThreshold; i++ {
		ev := delivery()
		ev.EventId = fmt.Sprintf("evt-health-%d", i)
		d.DispatchWithEndpoints(context.Background(), ev, "rule-1", "webhook", `["ep-health"]`)
	}
	_, failures := store.snapshot()
	if len(failures) != endpointDegradeThreshold {
		t.Fatalf("want %d failure updates, got %d", endpointDegradeThreshold, len(failures))
	}
	for i, f := range failures {
		if f.endpointID != "ep-health" || f.consec != i+1 {
			t.Fatalf("failure[%d] = %+v, want consecutive %d", i, f, i+1)
		}
		wantDegraded := i+1 >= endpointDegradeThreshold
		if f.degraded != wantDegraded {
			t.Fatalf("failure[%d] degraded=%v, want %v", i, f.degraded, wantDegraded)
		}
	}
	if got := counterValue(t, d.endpointDegraded.WithLabelValues()); got != 1 {
		t.Fatalf("notify_endpoint_degraded_total = %v, want 1", got)
	}

	feishu.setErr(nil)
	ev := delivery()
	ev.EventId = "evt-health-heal"
	d.DispatchWithEndpoints(context.Background(), ev, "rule-1", "webhook", `["ep-health"]`)
	successes, failures2 := store.snapshot()
	if len(successes) != 1 || successes[0] != "ep-health" {
		t.Fatalf("success must clear endpoint health, got %+v", successes)
	}
	if len(failures2) != len(failures) {
		t.Fatalf("success must not add failure update: %+v", failures2)
	}
	if got := counterValue(t, d.endpointDegraded.WithLabelValues()); got != 1 {
		t.Fatalf("degraded metric must not double count after heal, got %v", got)
	}

	// After heal, streak restarts from 0: a single failure is consecutive=1 and not degraded.
	feishu.setErr(channel.ErrChannelUnavailable)
	d.DispatchWithEndpoints(context.Background(), delivery(), "rule-1", "webhook", `["ep-health"]`)
	_, failures3 := store.snapshot()
	last := failures3[len(failures3)-1]
	if last.consec != 1 || last.degraded {
		t.Fatalf("failures after heal should restart at 1/healthy, got %+v", last)
	}
}

func TestEndpointHealthSkipsPersistenceWithoutDBStore(t *testing.T) {
	m := obs.NewMetrics()
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-nodb", UserID: "u", EndpointType: "feishu",
			URL: "https://open.feishu.cn/hook/a",
		}},
	}
	feishu := &signalSender{name: "feishu", sent: make(chan string, 1), failed: channel.ErrChannelUnavailable}
	d := NewDispatcher(store, &fakeChSender{name: "mail"}, nil, nil, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{},
		obs.NewLogger("test"), m)
	for i := 0; i < endpointDegradeThreshold; i++ {
		ev := delivery()
		ev.EventId = fmt.Sprintf("evt-nodb-%d", i)
		d.DispatchWithEndpoints(context.Background(), ev, "rule-1", "webhook", `["ep-nodb"]`)
	}
	if got := counterValue(t, d.endpointDegraded.WithLabelValues()); got != 1 {
		t.Fatalf("notify_endpoint_degraded_total = %v, want 1 even without DB store", got)
	}
}

var _ = errors.New // keep errors import if future assertions expand
var _ = hqv1.Market_A_SHARE

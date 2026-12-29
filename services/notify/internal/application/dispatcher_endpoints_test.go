package application

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

func TestMultiEndpointExplicitWhitelistRendersTwelveVarsAndSanitizesLog(t *testing.T) {
	feishu := &fakeChSender{name: "feishu"}
	mail := &fakeChSender{name: "mail"}
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{
			{
				ID: "ep-1", EndpointType: "feishu", URL: "https://open.feishu.cn/hook/a",
				Secret: "super-secret-key", TemplateBody: "[{{event_type}}] {{symbol}}@{{market}} {{price}} {{pct}} {{title}} ({{count}})",
			},
			{ID: "ep-2", EndpointType: "feishu", URL: "https://open.feishu.cn/hook/b"},
		},
	}
	d := NewDispatcher(store, testRegistry(mail, nil, nil, feishu, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.Dispatch(context.Background(), delivery(), "rule-1", "", `["ep-1"]`)
	if feishu.n != 1 {
		t.Fatalf("explicit whitelist should send only ep-1, got %d", feishu.n)
	}
	wantBody := "[rule_alert] 600000@A_SHARE 12.34 +2.00% 测试告警 (1)"
	if feishu.msgs[0].Body != wantBody {
		t.Fatalf("template rendered = %q, want %q", feishu.msgs[0].Body, wantBody)
	}
	if feishu.msgs[0].IMTarget == nil || feishu.msgs[0].IMTarget.Secret != "super-secret-key" {
		t.Fatalf("structured IMTarget missing: %+v", feishu.msgs[0].IMTarget)
	}
	for _, l := range store.logs {
		if strings.Contains(l.Recipient, "super-secret-key") {
			t.Fatalf("send_log leaked secret: %q", l.Recipient)
		}
	}
}

func TestPreferWebhookAndWecomNoDuplicateMailWhenEndpointPushed(t *testing.T) {
	feishu := &fakeChSender{name: "feishu"}
	dd := &fakeChSender{name: "dingtalk"}
	mail := &fakeChSender{name: "mail"}
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{
			{ID: "ep-1", EndpointType: "feishu", URL: "https://open.feishu.cn/hook/a"},
			{ID: "ep-2", EndpointType: "dd", URL: "https://oapi.dingtalk.com/robot/send?access_token=x"},
		},
	}
	d := NewDispatcher(store, testRegistry(mail, nil, dd, feishu, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.Dispatch(context.Background(), delivery(), "rule-1", "webhook", "")
	if feishu.n != 1 || dd.n != 1 {
		t.Fatalf("prefer=webhook should push all endpoints, feishu=%d dd=%d", feishu.n, dd.n)
	}
	if mail.n != 0 {
		t.Fatalf("prefer=webhook must NOT send duplicate email when endpoint pushed, got mail=%d", mail.n)
	}

	// 无可用端点时才降级发送兜底邮件。
	mail2 := &fakeChSender{name: "mail"}
	d2, _ := newTestDispatcher(&VipRow{PlanType: "free", ChannelDefault: "email"}, nil, mail2, nil, nil, nil)
	d2.Dispatch(context.Background(), delivery(), "rule-1", "wecom", "")
	if mail2.n != 1 {
		t.Fatalf("prefer=wecom with no endpoint should fall back to mail, got %d", mail2.n)
	}
}

func TestMultiEndpointWebhookInvalidURLSkippedAndFeatureFlagWorks(t *testing.T) {
	hook := &fakeChSender{name: "webhook"}
	mail := &fakeChSender{name: "mail"}
	store := &fakeDispatchStore{
		vip:       &VipRow{PlanType: "free", ChannelDefault: "email"},
		email:     "dev@example.com",
		developer: &DeveloperRow{AccessKey: "ak-1", PushMode: "webhook"},
		endpoints: []*WebhookEndpointRow{
			{ID: "ep-bad", EndpointType: "webhook", URL: "http://127.0.0.1/hook"},
		},
	}
	d := NewDispatcher(store, testRegistry(mail, nil, nil, nil, hook),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.Dispatch(context.Background(), delivery(), "rule-1", "", "")
	if hook.n != 0 || mail.n != 1 {
		t.Fatalf("invalid SSRF url must be skipped while mail succeeds: hook=%d mail=%d", hook.n, mail.n)
	}

	store.endpoints = []*WebhookEndpointRow{{ID: "ep-ok", EndpointType: "webhook", URL: "https://dev.example.com/hook"}}
	d.WithFeatureFlags(flagSet(map[string]string{"FF_NOTIFY_WEBHOOK_DISPATCH": "0"}))
	d.Dispatch(context.Background(), delivery(), "rule-1", "", "")
	if hook.n != 0 {
		t.Fatalf("webhook flag off should skip webhook, got %d", hook.n)
	}
}

func TestMarketAwareTradingHoursAndSanitizeRecipient(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	ny := time.FixedZone("EST", -5*3600)
	if !isMarketTradingHours("A_SHARE", time.Date(2026, 12, 15, 10, 30, 0, 0, cst)) {
		t.Fatal("A_SHARE 10:30 CST should be trading")
	}
	if isMarketTradingHours("A_SHARE", time.Date(2026, 12, 15, 12, 0, 0, 0, cst)) {
		t.Fatal("A_SHARE lunch break should not be trading")
	}
	if isMarketTradingHours("HK", time.Date(2026, 12, 15, 12, 30, 0, 0, cst)) {
		t.Fatal("HK lunch break should not be trading")
	}
	if !isMarketTradingHours("US", time.Date(2026, 12, 15, 10, 30, 0, 0, ny)) {
		t.Fatal("US 10:30 EST should be trading")
	}
	if !isMarketTradingHours("CRYPTO", time.Date(2026, 12, 19, 3, 0, 0, 0, cst)) {
		t.Fatal("CRYPTO should be 24x7")
	}
	if got := SanitizeSendLogRecipient("https://open.feishu.cn/hook/a|sec|kw"); got != "https://open.feishu.cn/hook/a" {
		t.Fatalf("SanitizeSendLogRecipient = %q", got)
	}
}

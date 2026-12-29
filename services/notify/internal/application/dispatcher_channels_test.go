package application

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/featureflags"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

type fakeDispatchStore struct {
	mu        sync.Mutex
	vip       *VipRow
	email     string
	phone     string
	logs      []*SendLogRow
	logErr    error
	developer *DeveloperRow
	endpoints []*WebhookEndpointRow
	epErr     error
}

func (f *fakeDispatchStore) VipByID(context.Context, string) (*VipRow, error) { return f.vip, nil }
func (f *fakeDispatchStore) EmailOfUser(context.Context, string) (string, error) {
	return f.email, nil
}
func (f *fakeDispatchStore) PhoneOfUser(context.Context, string) (string, error) {
	return f.phone, nil
}
func (f *fakeDispatchStore) InsertSendLogs(_ context.Context, logs []*SendLogRow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, logs...)
	return f.logErr
}
func (f *fakeDispatchStore) DeveloperByUser(context.Context, string) (*DeveloperRow, error) {
	return f.developer, nil
}
func (f *fakeDispatchStore) WebhookEndpointsByUser(context.Context, string) ([]*WebhookEndpointRow, error) {
	return f.endpoints, f.epErr
}

type fakeChSender struct {
	mu   sync.Mutex
	name string
	n    int
	msgs []channel.OutboundMessage
}

func (f *fakeChSender) Name() string { return f.name }
func (f *fakeChSender) Send(_ context.Context, msg channel.OutboundMessage) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	f.msgs = append(f.msgs, msg)
	return f.name + "-id", nil
}

func delivery() *hqv1.AlertDelivery {
	return &hqv1.AlertDelivery{
		EventId: "evt-1", UserId: "01900000-0000-7000-8000-000000000007", Market: hqv1.Market_A_SHARE,
		Symbol: "600000", Title: "测试告警", DetailJson: `{"price":12.34,"changeRate":2.0}`, TriggerTs: 1788600000000,
	}
}

func testRegistry(mail, sms, dd, feishu, webhook channel.ChannelSender) *channel.SenderRegistry {
	reg := channel.NewSenderRegistry()
	if mail != nil {
		reg.Register("mail", mail)
	}
	if sms != nil {
		reg.Register("sms", sms)
	}
	if dd != nil {
		reg.Register("dingtalk", dd)
	}
	if feishu != nil {
		reg.Register("feishu", feishu)
	}
	if webhook != nil {
		reg.Register("webhook", webhook)
	}
	return reg
}

func newTestDispatcher(vip *VipRow, endpoints []*WebhookEndpointRow, mail, sms, dd, feishu channel.ChannelSender) (*Dispatcher, *fakeDispatchStore) {
	store := &fakeDispatchStore{vip: vip, email: "u@example.com", endpoints: endpoints}
	d := NewDispatcher(store, testRegistry(mail, sms, dd, feishu, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}),
		DispatchConfig{MajorPct: 9.8}, obs.NewLogger("test"), obs.NewMetrics())
	return d, store
}

func TestEmailDefaultOnlyMail(t *testing.T) {
	mail, sms := &fakeChSender{name: "mail"}, &fakeChSender{name: "sms"}
	d, store := newTestDispatcher(&VipRow{PlanType: "free", ChannelDefault: "email"}, nil, mail, sms, nil, nil)
	d.Dispatch(context.Background(), delivery(), "", "", "")
	if mail.n != 1 || sms.n != 0 {
		t.Fatalf("mail=%d sms=%d, want 1/0", mail.n, sms.n)
	}
	if len(store.logs) != 1 || store.logs[0].Status != "SENT" {
		t.Fatalf("unexpected logs: %+v", store.logs)
	}
}

func TestDingtalkEndpointBoundSendsIMPlusMailAndUnboundDegrades(t *testing.T) {
	dd, mail := &fakeChSender{name: "dingtalk"}, &fakeChSender{name: "mail"}
	eps := []*WebhookEndpointRow{{ID: "ep-dd", EndpointType: "dd", URL: "https://oapi.dingtalk.com/robot/send?access_token=x"}}
	d, store := newTestDispatcher(&VipRow{PlanType: "vip1", ChannelDefault: "dd"}, eps, mail, nil, dd, nil)
	d.Dispatch(context.Background(), delivery(), "", "", "")
	if dd.n != 1 || mail.n != 1 || len(store.logs) != 2 {
		t.Fatalf("dd=%d mail=%d logs=%d, want 1/1/2", dd.n, mail.n, len(store.logs))
	}

	mail2 := &fakeChSender{name: "mail"}
	d2, store2 := newTestDispatcher(&VipRow{PlanType: "vip1", ChannelDefault: "dd"}, nil, mail2, nil, dd, nil)
	d2.Dispatch(context.Background(), delivery(), "", "", "")
	if mail2.n != 1 || len(store2.logs) != 1 || store2.logs[0].Channel != "mail" {
		t.Fatalf("unbound dd should degrade to mail only, mail=%d logs=%+v", mail2.n, store2.logs)
	}
}

func TestFreeUserSMSDeniedAndNoVipDefaultsToEmail(t *testing.T) {
	mail, sms := &fakeChSender{name: "mail"}, &fakeChSender{name: "sms"}
	d, _ := newTestDispatcher(&VipRow{PlanType: "free", ChannelDefault: "sms"}, nil, mail, sms, nil, nil)
	d.Dispatch(context.Background(), delivery(), "", "", "")
	if sms.n != 0 || mail.n != 1 {
		t.Fatalf("free user sms=%d mail=%d, want 0/1", sms.n, mail.n)
	}

	mail2 := &fakeChSender{name: "mail"}
	d2, _ := newTestDispatcher(nil, nil, mail2, nil, nil, nil)
	d2.Dispatch(context.Background(), delivery(), "", "", "")
	if mail2.n != 1 {
		t.Fatalf("nil vip default mail=%d, want 1", mail2.n)
	}
}

func TestSMSSendsToPhoneWithJSONTemplateParams(t *testing.T) {
	sms, mail := &fakeChSender{name: "sms"}, &fakeChSender{name: "mail"}
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "sms", AllowSMS: true},
		email: "u@example.com", phone: "13800138000",
	}
	d := NewDispatcher(store, testRegistry(mail, sms, nil, nil, nil), channel.NewCircuitBreaker(nil, channel.Limits{}),
		DispatchConfig{MajorPct: 9.8}, obs.NewLogger("test"), obs.NewMetrics())
	d.Dispatch(context.Background(), delivery(), "rule-1", "", "")
	if sms.n != 1 || mail.n != 1 {
		t.Fatalf("sms=%d mail=%d, want 1/1", sms.n, mail.n)
	}
	msg := sms.msgs[0]
	if msg.Recipient != "13800138000" || !json.Valid([]byte(msg.Body)) {
		t.Fatalf("invalid sms msg: %+v", msg)
	}
}

type flakySender struct {
	name     string
	failures int
	n        int
}

func (f *flakySender) Name() string { return f.name }
func (f *flakySender) Send(context.Context, channel.OutboundMessage) (string, error) {
	f.n++
	if f.n <= f.failures {
		return "", errors.New("temporary provider error")
	}
	return f.name + "-ok", nil
}

type unavailableSender struct {
	name string
	n    int
}

func (u *unavailableSender) Name() string { return u.name }
func (u *unavailableSender) Send(context.Context, channel.OutboundMessage) (string, error) {
	u.n++
	return "", channel.ErrChannelUnavailable
}

func TestRetryPolicyRetriesTransientAndSkipsUnavailable(t *testing.T) {
	store := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"}, email: "u@example.com"}
	flaky := &flakySender{name: "mail", failures: 2}
	d := NewDispatcher(store, testRegistry(flaky, nil, nil, nil, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.Dispatch(context.Background(), delivery(), "rule-1", "", "")
	if flaky.n != 3 || len(store.logs) != 1 || store.logs[0].Status != "SENT" || store.logs[0].ProviderMsgID != "mail-ok" {
		t.Fatalf("flaky n=%d logs=%+v", flaky.n, store.logs)
	}

	store2 := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"}, email: "u@example.com"}
	unavail := &unavailableSender{name: "mail"}
	d2 := NewDispatcher(store2, testRegistry(unavail, nil, nil, nil, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d2.Dispatch(context.Background(), delivery(), "rule-1", "", "")
	if unavail.n != 1 || len(store2.logs) != 1 || store2.logs[0].Status != "FAIL" {
		t.Fatalf("unavailable should not retry: n=%d logs=%+v", unavail.n, store2.logs)
	}
}

func flagSet(values map[string]string) *featureflags.Set {
	return featureflags.NewWithLookup("FF", map[string]int{
		"notify_im_dispatch":      100,
		"notify_webhook_dispatch": 100,
	}, func(k string) (string, bool) { v, ok := values[k]; return v, ok })
}

func TestFeatureFlagDisablesIMAndDegradesToMail(t *testing.T) {
	dd, mail := &fakeChSender{name: "dingtalk"}, &fakeChSender{name: "mail"}
	eps := []*WebhookEndpointRow{{ID: "ep-dd", EndpointType: "dd", URL: "https://oapi.dingtalk.com/robot/send?access_token=x"}}
	d, store := newTestDispatcher(&VipRow{PlanType: "vip1", ChannelDefault: "dd"}, eps, mail, nil, dd, nil)
	d.WithFeatureFlags(flagSet(map[string]string{"FF_NOTIFY_IM_DISPATCH": "0"}))
	d.Dispatch(context.Background(), delivery(), "", "", "")
	if dd.n != 0 || mail.n != 1 || len(store.logs) != 1 || store.logs[0].Channel != "mail" {
		t.Fatalf("flag off dd=%d mail=%d logs=%+v", dd.n, mail.n, store.logs)
	}
}

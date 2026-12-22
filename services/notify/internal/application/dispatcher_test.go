// Dispatcher 单测：渠道偏好决策 / IM 绑定缺失降级 / 熔断降级 / send_log 落库。
package application

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/featureflags"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/channel"
	"github.com/redis/go-redis/v9"
)

// fakeDispatchStore 决策器持久化桩。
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

func (f *fakeDispatchStore) VipByID(context.Context, string) (*VipRow, error) {
	if f.vip == nil {
		return nil, nil
	}
	return f.vip, nil
}
func (f *fakeDispatchStore) EmailOfUser(context.Context, string) (string, error) { return f.email, nil }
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

// fakeChSender 记录发送的通道适配器桩。
type fakeChSender struct {
	name string
	n    int
	msgs []channel.OutboundMessage
}

func (f *fakeChSender) Name() string { return f.name }
func (f *fakeChSender) Send(_ context.Context, msg channel.OutboundMessage) (string, error) {
	f.n++
	f.msgs = append(f.msgs, msg)
	return f.name + "-id", nil
}

func delivery() *hqv1.AlertDelivery {
	return &hqv1.AlertDelivery{
		EventId: "evt-1", UserId: "01900000-0000-7000-8000-000000000007", Market: hqv1.Market_A_SHARE,
		Symbol: "600000", Title: "测试告警", DetailJson: `{"changeRate":2.0}`, TriggerTs: 1788600000000,
	}
}

func newTestDispatcher(vip *VipRow, mail, sms, dd, feishu channel.Sender) (*Dispatcher, *fakeDispatchStore) {
	store := &fakeDispatchStore{vip: vip, email: "u@example.com"}
	d := NewDispatcher(store, mail, sms, dd, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}),
		DispatchConfig{MajorPct: 9.8}, obs.NewLogger("test"), obs.NewMetrics())
	return d, store
}

func TestEmailDefaultOnlyMail(t *testing.T) {
	mail, sms := &fakeChSender{name: "mail"}, &fakeChSender{name: "sms"}
	d, store := newTestDispatcher(&VipRow{PlanType: "free", ChannelDefault: "email"}, mail, sms, nil, nil)
	d.Dispatch(context.Background(), delivery(), "", "")
	if mail.n != 1 || sms.n != 0 {
		t.Fatalf("邮件默认：mail=%d sms=%d，期望 1/0", mail.n, sms.n)
	}
	if len(store.logs) != 1 || store.logs[0].Status != "SENT" {
		t.Fatalf("send_log 期望 1 条 SENT，got %+v", store.logs)
	}
}

func TestDingtalkBoundSendsIMPlusMail(t *testing.T) {
	dd, mail := &fakeChSender{name: "dd"}, &fakeChSender{name: "mail"}
	d, store := newTestDispatcher(&VipRow{
		PlanType: "vip1", ChannelDefault: "dd", DingtalkWebhook: "https://oapi.dingtalk.com/robot/send?access_token=x",
	}, mail, nil, dd, nil)
	d.Dispatch(context.Background(), delivery(), "", "")
	if dd.n != 1 || mail.n != 1 {
		t.Fatalf("钉钉绑定：dd=%d mail=%d，期望 1/1（IM+邮件备份）", dd.n, mail.n)
	}
	if len(store.logs) != 2 {
		t.Fatalf("send_log 期望 2 条，got %d", len(store.logs))
	}
}

func TestDingtalkUnboundDegradesToMail(t *testing.T) {
	mail := &fakeChSender{name: "mail"}
	d, store := newTestDispatcher(&VipRow{PlanType: "vip1", ChannelDefault: "dd"}, mail, nil, nil, nil)
	d.Dispatch(context.Background(), delivery(), "", "")
	if mail.n != 1 {
		t.Fatalf("未绑定降级：mail=%d 期望 1", mail.n)
	}
	for _, l := range store.logs {
		if l.Channel == "dd" {
			t.Fatal("未绑定时不应尝试钉钉通道")
		}
	}
}

func TestFreeUserSMSDenied(t *testing.T) {
	mail, sms := &fakeChSender{name: "mail"}, &fakeChSender{name: "sms"}
	// 免费用户 allow_sms=false，即使误配 channel_default=sms 也降级
	d, _ := newTestDispatcher(&VipRow{PlanType: "free", ChannelDefault: "sms"}, mail, sms, nil, nil)
	d.Dispatch(context.Background(), delivery(), "", "")
	if sms.n != 0 {
		t.Fatalf("免费用户短信应被拒绝，实际发送 %d 条", sms.n)
	}
	if mail.n != 1 {
		t.Fatalf("降级邮件应发送 1 条，实际 %d", mail.n)
	}
}

func TestNoVipRowDefaultsToEmail(t *testing.T) {
	mail := &fakeChSender{name: "mail"}
	d, _ := newTestDispatcher(nil, mail, nil, nil, nil) // vip==nil → 免费口径
	d.Dispatch(context.Background(), delivery(), "", "")
	if mail.n != 1 {
		t.Fatalf("无套餐默认邮件，mail=%d", mail.n)
	}
}

func TestSubscribePreferOverridesUserDefault(t *testing.T) {
	// 用户默认邮件，但订阅级 channel_prefer=dd（VIP 且已绑定）→ 走钉钉+邮件备份
	dd, mail := &fakeChSender{name: "dd"}, &fakeChSender{name: "mail"}
	d, _ := newTestDispatcher(&VipRow{
		PlanType: "vip1", ChannelDefault: "email", DingtalkWebhook: "https://oapi.dingtalk.com/robot?access_token=x",
	}, mail, nil, dd, nil)
	d.Dispatch(context.Background(), delivery(), "01900000-0000-7000-8000-000000000005", "dd")
	if dd.n != 1 || mail.n != 1 {
		t.Fatalf("订阅级覆盖：dd=%d mail=%d，期望 1/1", dd.n, mail.n)
	}
}

func TestSubscribePreferUnboundDegradesToMail(t *testing.T) {
	// 订阅级偏好 feishu 但未绑定飞书 → 降级邮件
	mail := &fakeChSender{name: "mail"}
	d, _ := newTestDispatcher(&VipRow{PlanType: "vip1", ChannelDefault: "email"}, mail, nil, nil, nil)
	d.Dispatch(context.Background(), delivery(), "01900000-0000-7000-8000-000000000005", "feishu")
	if mail.n != 1 {
		t.Fatalf("未绑定飞书应降级邮件，mail=%d", mail.n)
	}
}

func TestDeveloperWebhookSendLog(t *testing.T) {
	// webhook 通道经 d.send 落库（send_log channel=webhook）
	hook := &fakeChSender{name: "webhook"}
	store := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"},
		email:     "dev@example.com",
		developer: &DeveloperRow{PushMode: "webhook", HookURL: "https://dev.example.com/hook", AppSecret: "s3cr3t"}}
	d := NewDispatcher(store, &fakeChSender{name: "mail"}, nil, nil, nil,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.send(context.Background(), "webhook", hook, channel.OutboundMessage{
		UserID: "01900000-0000-7000-8000-000000000007", EventID: "evt-1", RuleID: "01900000-0000-7000-8000-000000000005", Recipient: "https://dev.example.com/hook", Body: "{}"}, false)
	if hook.n != 1 {
		t.Fatalf("webhook send 应记录 1 次，got %d", hook.n)
	}
	if len(store.logs) != 1 || store.logs[0].Channel != "webhook" {
		t.Fatalf("webhook send_log 应落库: %+v", store.logs)
	}
}

func TestDeveloperWebhookInvalidURLSkipped(t *testing.T) {
	// 私网 hook_url 被 SSRF 校验拒绝 → 不触发 webhook 投递，用户邮件通道照常
	store := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"}, email: "dev@example.com",
		developer: &DeveloperRow{PushMode: "webhook", HookURL: "http://127.0.0.1/hook", AppSecret: "s3cr3t"}}
	mail := &fakeChSender{name: "mail"}
	d := NewDispatcher(store, mail, nil, nil, nil,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.Dispatch(context.Background(), delivery(), "01900000-0000-7000-8000-000000000005", "")
	for _, l := range store.logs {
		if l.Channel == "webhook" {
			t.Fatal("私网 hook_url 不应触发 webhook 投递")
		}
	}
	if mail.n != 1 {
		t.Fatalf("邮件兜底应照常发送，mail=%d", mail.n)
	}
}

// flakySender 前 failures 次失败，之后成功。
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

type unavailableSender struct{ name string }

func (u *unavailableSender) Name() string { return u.name }
func (u *unavailableSender) Send(context.Context, channel.OutboundMessage) (string, error) {
	return "", channel.ErrChannelUnavailable
}

func TestSendRetriesWithBackoffThenSucceeds(t *testing.T) {
	store := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"}}
	sender := &flakySender{name: "mail", failures: 2}
	d := NewDispatcher(store, sender, nil, nil, nil,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.send(context.Background(), "mail", sender, channel.OutboundMessage{
		UserID: "01900000-0000-7000-8000-000000000007", EventID: "evt-r", RuleID: "01900000-0000-7000-8000-000000000005",
		Recipient: "u@example.com"}, true)
	if sender.n != 3 {
		t.Fatalf("临时失败应重试至成功共 3 次，got %d", sender.n)
	}
	if len(store.logs) != 1 || store.logs[0].Status != "SENT" || store.logs[0].ProviderMsgID != "mail-ok" {
		t.Fatalf("期望 1 条 SENT 日志，got %+v", store.logs)
	}
}

func TestSendDoesNotRetryUnavailableChannel(t *testing.T) {
	store := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"}}
	sender := &unavailableSender{name: "sms"}
	d := NewDispatcher(store, &fakeChSender{name: "mail"}, nil, nil, nil,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.send(context.Background(), "sms", sender, channel.OutboundMessage{
		UserID: "01900000-0000-7000-8000-000000000007", EventID: "evt-u", RuleID: "01900000-0000-7000-8000-000000000005",
		Recipient: "13800000000"}, true)
	// unavailableSender.n 未计数；通过 send_log 验证只落库 FAIL 一次且未 panic（ErrChannelUnavailable 不重试）
	if len(store.logs) != 1 || store.logs[0].Status != "FAIL" {
		t.Fatalf("未配置通道应单次 FAIL 日志，got %+v", store.logs)
	}
}

func flagSet(t *testing.T, values map[string]string) *featureflags.Set {
	t.Helper()
	return featureflags.NewWithLookup("FF", map[string]int{
		"notify_im_dispatch":      100,
		"notify_webhook_dispatch": 100,
	}, func(k string) (string, bool) { v, ok := values[k]; return v, ok })
}

func TestFeatureFlagDisablesIMAndDegradesToMail(t *testing.T) {
	dd, mail := &fakeChSender{name: "dd"}, &fakeChSender{name: "mail"}
	d, store := newTestDispatcher(&VipRow{
		PlanType: "vip1", ChannelDefault: "dd", DingtalkWebhook: "https://oapi.dingtalk.com/robot/send?access_token=x",
	}, mail, nil, dd, nil)
	d.WithFeatureFlags(flagSet(t, map[string]string{"FF_NOTIFY_IM_DISPATCH": "0"}))
	d.Dispatch(context.Background(), delivery(), "", "")
	if dd.n != 0 {
		t.Fatalf("flag off should skip dd, got %d sends", dd.n)
	}
	if mail.n != 1 {
		t.Fatalf("flag off should degrade to mail, got %d", mail.n)
	}
	if len(store.logs) != 1 || store.logs[0].Channel != "mail" {
		t.Fatalf("unexpected send logs: %+v", store.logs)
	}
}

func TestFeatureFlagDisablesDeveloperWebhook(t *testing.T) {
	hook := &fakeChSender{name: "webhook"}
	store := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"},
		email:     "dev@example.com",
		developer: &DeveloperRow{PushMode: "webhook", HookURL: "https://dev.example.com/hook", AppSecret: "s3cr3t"}}
	mail := &fakeChSender{name: "mail"}
	d := NewDispatcher(store, mail, nil, nil, nil,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics()).
		WithFeatureFlags(flagSet(t, map[string]string{"FF_NOTIFY_WEBHOOK_DISPATCH": "0"}))
	d.Dispatch(context.Background(), delivery(), "01900000-0000-7000-8000-000000000005", "")
	for _, l := range store.logs {
		if l.Channel == "webhook" {
			t.Fatal("webhook flag off should skip developer webhook")
		}
	}
	if mail.n != 1 {
		t.Fatalf("mail should still deliver, got %d", mail.n)
	}
	_ = hook
}

func TestFeatureFlagPercentageRolloutDeterministicPerUser(t *testing.T) {
	d, _ := newTestDispatcher(&VipRow{PlanType: "free", ChannelDefault: "email"}, &fakeChSender{name: "mail"}, nil, nil, nil)
	d.WithFeatureFlags(flagSet(t, map[string]string{"FF_NOTIFY_WEBHOOK_DISPATCH": "50%"}))
	u1 := "01900000-0000-7000-8000-000000000007"
	if d.flagEnabled("notify_webhook_dispatch", u1) != d.flagEnabled("notify_webhook_dispatch", u1) {
		t.Fatal("rollout must be deterministic for same user")
	}
}

// fakeRedisCounter 启动最小 RESP 服务，GET 恒返回 value（用于触发 CircuitBreaker 日额度拒绝）。
func fakeRedisCounter(t *testing.T, value int64) *redis.Client {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				for {
					args, err := readRESPCommand(br)
					if err != nil {
						return
					}
					if len(args) == 0 {
						continue
					}
					switch strings.ToUpper(args[0]) {
					case "HELLO":
						_, _ = conn.Write([]byte("*0\r\n"))
					case "GET":
						v := strconv.FormatInt(value, 10)
						fmt.Fprintf(conn, "$%d\r\n%s\r\n", len(v), v)
					case "PING":
						_, _ = conn.Write([]byte("+PONG\r\n"))
					default:
						_, _ = conn.Write([]byte("+OK\r\n"))
					}
				}
			}(c)
		}
	}()
	rdb := redis.NewClient(&redis.Options{
		Addr: ln.Addr().String(), Protocol: 2, DisableIdentity: true, MaxRetries: -1,
	})
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

func readRESPCommand(br *bufio.Reader) ([]string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		hdr, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimRight(hdr, "\r\n")
		if !strings.HasPrefix(hdr, "$") {
			return nil, fmt.Errorf("unexpected resp %q", hdr)
		}
		l, err := strconv.Atoi(hdr[1:])
		if err != nil {
			return nil, err
		}
		buf := make([]byte, l+2)
		if _, err := ioReadFull(br, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:l]))
	}
	return args, nil
}

func ioReadFull(br *bufio.Reader, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := br.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func TestMailQuotaExceededSkipsMailSend(t *testing.T) {
	rdb := fakeRedisCounter(t, 1)
	breaker := channel.NewCircuitBreaker(rdb, channel.Limits{MailDaily: 1})
	store := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"}, email: "u@example.com"}
	mail := &fakeChSender{name: "mail"}
	d := NewDispatcher(store, mail, nil, nil, nil, breaker, DispatchConfig{MajorPct: 9.8},
		obs.NewLogger("test"), obs.NewMetrics())
	d.Dispatch(context.Background(), delivery(), "01900000-0000-7000-8000-000000000005", "")
	if mail.n != 0 {
		t.Fatalf("mail quota exceeded must not call mail.Send, got %d", mail.n)
	}
}

func TestSMSSendsToPhoneWithJSONTemplateParams(t *testing.T) {
	sms, mail := &fakeChSender{name: "sms"}, &fakeChSender{name: "mail"}
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "sms", AllowSMS: true},
		email: "u@example.com", phone: "13800138000",
	}
	d := NewDispatcher(store, mail, sms, nil, nil, channel.NewCircuitBreaker(nil, channel.Limits{}),
		DispatchConfig{MajorPct: 9.8}, obs.NewLogger("test"), obs.NewMetrics())
	d.Dispatch(context.Background(), delivery(), "01900000-0000-7000-8000-000000000005", "")
	if sms.n != 1 || mail.n != 1 {
		t.Fatalf("sms=%d mail=%d, want 1/1", sms.n, mail.n)
	}
	msg := sms.msgs[0]
	if msg.Recipient != "13800138000" {
		t.Fatalf("sms recipient = %q, want phone", msg.Recipient)
	}
	if !json.Valid([]byte(msg.Body)) {
		t.Fatalf("sms body must be valid JSON, got %q", msg.Body)
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(msg.Body), &params); err != nil {
		t.Fatalf("unmarshal sms body: %v", err)
	}
	if params["symbol"] != "600000" {
		t.Fatalf("sms params missing symbol: %+v", params)
	}
}

func TestMultiEndpointExplicitWhitelistRendersTemplateAndLogs(t *testing.T) {
	feishu := &fakeChSender{name: "feishu"}
	mail := &fakeChSender{name: "mail"}
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{
			{ID: "ep-1", EndpointType: "feishu", URL: "https://open.feishu.cn/hook/a", Secret: "sk", TemplateBody: "{{symbol}}@{{market}} {{title}}"},
			{ID: "ep-2", EndpointType: "feishu", URL: "https://open.feishu.cn/hook/b"},
		},
	}
	d := NewDispatcher(store, mail, nil, nil, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.DispatchWithEndpoints(context.Background(), delivery(), "rule-1", "", `["ep-1"]`)
	if feishu.n != 1 {
		t.Fatalf("explicit whitelist should send only ep-1, got %d", feishu.n)
	}
	if got := feishu.msgs[0].Body; got != "600000@A_SHARE 测试告警" {
		t.Fatalf("template rendered body = %q", got)
	}
	if feishu.msgs[0].Recipient != "https://open.feishu.cn/hook/a" {
		t.Fatalf("recipient = %q, want sanitized url", feishu.msgs[0].Recipient)
	}
	if feishu.msgs[0].IMTarget == nil || feishu.msgs[0].IMTarget.URL != "https://open.feishu.cn/hook/a" || feishu.msgs[0].IMTarget.Secret != "sk" {
		t.Fatalf("structured IMTarget missing: %+v", feishu.msgs[0].IMTarget)
	}
	if mail.n != 1 {
		t.Fatalf("mail backup expected once, got %d", mail.n)
	}
	found := false
	for _, l := range store.logs {
		if l.Channel == "feishu" && l.Status == "SENT" && l.RuleID == "rule-1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing feishu send log: %+v", store.logs)
	}
}

func TestMultiEndpointPreferWebhookPushesAllEnabledEndpoints(t *testing.T) {
	feishu := &fakeChSender{name: "feishu"}
	dd := &fakeChSender{name: "dd"}
	mail := &fakeChSender{name: "mail"}
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{
			{ID: "ep-1", EndpointType: "feishu", URL: "https://open.feishu.cn/hook/a"},
			{ID: "ep-2", EndpointType: "dd", URL: "https://oapi.dingtalk.com/robot/send?access_token=x"},
		},
	}
	d := NewDispatcher(store, mail, nil, dd, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.DispatchWithEndpoints(context.Background(), delivery(), "rule-1", "webhook", "")
	if feishu.n != 1 || dd.n != 1 {
		t.Fatalf("prefer=webhook should push all endpoints, feishu=%d dd=%d", feishu.n, dd.n)
	}
	if mail.n != 1 {
		t.Fatalf("mail backup expected, got %d", mail.n)
	}
}

func TestMultiEndpointNoneConfiguredFallsBackToDeveloperHook(t *testing.T) {
	mail := &fakeChSender{name: "mail"}
	store := &fakeDispatchStore{
		vip:       &VipRow{PlanType: "free", ChannelDefault: "email"},
		email:     "u@example.com",
		developer: &DeveloperRow{PushMode: "email", HookURL: "https://dev.example.com/hook", AppSecret: "s"},
	}
	d := NewDispatcher(store, mail, nil, nil, nil,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	// HookURL is not used because push_mode != webhook; mail still delivered.
	d.DispatchWithEndpoints(context.Background(), delivery(), "rule-1", "webhook", "")
	if mail.n != 1 {
		t.Fatalf("mail expected, got %d", mail.n)
	}
	for _, l := range store.logs {
		if l.Channel == "webhook" {
			t.Fatalf("developer webhook should not send when push_mode=email: %+v", l)
		}
	}
}

func TestMarketAwareTradingHours(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	ny := time.FixedZone("EST", -5*3600)
	now := time.Date(2026, 12, 15, 10, 30, 0, 0, cst) // Tuesday 10:30 CST = 21:30 prev day NY
	if !isMarketTradingHours("A_SHARE", now) {
		t.Fatal("A_SHARE 10:30 CST should be trading")
	}
	if isMarketTradingHours("A_SHARE", time.Date(2026, 12, 15, 12, 0, 0, 0, cst)) {
		t.Fatal("A_SHARE lunch break should not be trading")
	}
	if isMarketTradingHours("HK", time.Date(2026, 12, 15, 12, 30, 0, 0, cst)) {
		t.Fatal("HK lunch break should not be trading")
	}
	if !isMarketTradingHours("HK", time.Date(2026, 12, 15, 14, 0, 0, 0, cst)) {
		t.Fatal("HK 14:00 should be trading")
	}
	if !isMarketTradingHours("US", time.Date(2026, 12, 15, 10, 30, 0, 0, ny)) {
		t.Fatal("US 10:30 EST should be trading")
	}
	if !isMarketTradingHours("CRYPTO", time.Date(2026, 12, 19, 3, 0, 0, 0, cst)) {
		t.Fatal("CRYPTO should be 24x7")
	}
}

func TestSanitizeSendLogRecipientStripsSecretAndKeyword(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"https://open.feishu.cn/hook/a|sk", "https://open.feishu.cn/hook/a"},
		{"https://oapi.dingtalk.com/robot/send?access_token=x|sec|kw", "https://oapi.dingtalk.com/robot/send?access_token=x"},
		{"https://dev.example.com/hook", "https://dev.example.com/hook"},
		{"13800138000", "13800138000"},
	}
	for _, c := range cases {
		if got := SanitizeSendLogRecipient(c.in); got != c.want {
			t.Fatalf("SanitizeSendLogRecipient(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestMultiEndpointIMSecretNotPersistedInSendLog(t *testing.T) {
	feishu := &fakeChSender{name: "feishu"}
	mail := &fakeChSender{name: "mail"}
	store := &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-1", EndpointType: "feishu", URL: "https://open.feishu.cn/hook/a",
			Secret: "super-secret-key", TemplateBody: "{{symbol}}",
		}},
	}
	d := NewDispatcher(store, mail, nil, nil, feishu,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	d.DispatchWithEndpoints(context.Background(), delivery(), "rule-1", "", `["ep-1"]`)
	if feishu.n != 1 {
		t.Fatalf("feishu sends = %d, want 1", feishu.n)
	}
	if feishu.msgs[0].Recipient != "https://open.feishu.cn/hook/a" {
		t.Fatalf("recipient must be sanitized url, got %q", feishu.msgs[0].Recipient)
	}
	if feishu.msgs[0].IMTarget == nil || feishu.msgs[0].IMTarget.Secret != "super-secret-key" {
		t.Fatalf("sender must receive structured secret, got %+v", feishu.msgs[0].IMTarget)
	}
	found := false
	for _, l := range store.logs {
		if l.Channel != "feishu" {
			continue
		}
		found = true
		if strings.Contains(l.Recipient, "super-secret-key") || strings.Contains(l.Recipient, "|") {
			t.Fatalf("send_log recipient leaked secret: %q", l.Recipient)
		}
		if l.Recipient != "https://open.feishu.cn/hook/a" {
			t.Fatalf("send_log recipient = %q, want sanitized url", l.Recipient)
		}
	}
	if !found {
		t.Fatalf("missing feishu send log: %+v", store.logs)
	}
}

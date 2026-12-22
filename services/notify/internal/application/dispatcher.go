// 投递决策器（docs/10 §4.1）：渠道偏好 → 熔断/额度检查 → 通道发送 → send_log 落库。
// 决策规则：
//
//	优先短信：allow_sms + 熔断全过 → 短信+邮件（邮件永远兜底）；任一不过 → 仅邮件（DEGRADED）
//	优先邮件：仅邮件；重大振幅（DetailJson.changeRate 绝对值 >= MajorPct）尝试补发短信
package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"

	"github.com/hqpush/gate/packages/featureflags"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/channel"
)

// DispatchStore 决策器持久化接口（PostgreSQL 适配实现）。
type DispatchStore interface {
	VipByID(ctx context.Context, userID string) (*VipRow, error)
	EmailOfUser(ctx context.Context, userID string) (string, error)
	PhoneOfUser(ctx context.Context, userID string) (string, error)
	InsertSendLogs(ctx context.Context, logs []*SendLogRow) error
	DeveloperByUser(ctx context.Context, userID string) (*DeveloperRow, error)
}

// DeveloperRow 开发者推送配置（api_developer_config，docs/10 §6 L3 开放层）。
type DeveloperRow struct {
	PushMode  string // ws|webhook
	HookURL   string
	AppSecret string // HMAC 签名密钥（出站 X-Hook-Sign）
}

// VipRow 套餐查询结果（user_vip）。
type VipRow struct {
	PlanType        string
	AllowSMS        bool
	ChannelDefault  string // sms|email|dd|feishu
	DingtalkWebhook string // 钉钉群机器人绑定：URL[|secret][|keyword]（docs/10 §4 IM 渠道）
	FeishuWebhook   string // 飞书群机器人绑定
}

// SendLogRow 发送记录（notify_send_log）。
type SendLogRow struct {
	UserID        string
	RuleID        string
	EventID       string
	Channel       string // mail|sms
	Provider      string
	Recipient     string
	ProviderMsgID string
	Status        string // SENT|FAIL
	Error         string
}

// DispatchConfig 决策器配置。
type DispatchConfig struct {
	MajorPct float64 // 重大振幅阈值（百分比），优先邮件模式下触发短信补发
}

// Dispatcher 渠道投递决策器。sms/mail 为 nil 时用 unavailable 占位（恒降级）。
type Dispatcher struct {
	store   DispatchStore
	mail    channel.Sender
	sms     channel.Sender
	dd      channel.Sender // 钉钉群机器人（docs/10 §4 IM 渠道）
	feishu  channel.Sender // 飞书群机器人
	breaker *channel.CircuitBreaker
	cfg     DispatchConfig
	flags   *featureflags.Set
	log     *slog.Logger

	sent    *prometheus.CounterVec
	failed  *prometheus.CounterVec
	degrad  *prometheus.CounterVec
	retries *prometheus.CounterVec

	queueFull *prometheus.CounterVec
	queue     chan dispatchJob
	wg        sync.WaitGroup
	started   bool
	mu        sync.Mutex
}

type dispatchJob struct {
	ctx      context.Context
	delivery *hqv1.AlertDelivery
	ruleID   string
	prefer   string
}

func NewDispatcher(store DispatchStore, mail, sms channel.Sender, dd, feishu channel.Sender,
	breaker *channel.CircuitBreaker, cfg DispatchConfig, log *slog.Logger, m *obs.Metrics) *Dispatcher {
	if mail == nil {
		mail = unavailable{name: "mail"}
	}
	if sms == nil {
		sms = unavailable{name: "sms"}
	}
	return &Dispatcher{
		store: store, mail: mail, sms: sms, dd: dd, feishu: feishu,
		breaker: breaker, cfg: cfg, log: log,
		sent:      m.Counter("notify_channel_sent_total", "通道发送成功数", "channel"),
		failed:    m.Counter("notify_channel_failed_total", "通道发送失败数", "channel"),
		degrad:    m.Counter("notify_channel_degraded_total", "短信降级邮件次数", "reason"),
		retries:   m.Counter("notify_channel_retries_total", "渠道发送重试次数", "channel"),
		queueFull: m.Counter("notify_dispatch_queue_full_total", "渠道异步队列满丢事件数"),
	}
}

// WithFeatureFlags 注入灰度开关集合（docs/13 §三 配置中心与特性开关）；
// 未注入时保持既有全量行为（兼容单测/未启用灰度）。
func (d *Dispatcher) WithFeatureFlags(f *featureflags.Set) *Dispatcher {
	d.flags = f
	return d
}

// flagEnabled 灰度判断：未注入开关集合视为开启（保持既有行为）。
func (d *Dispatcher) flagEnabled(name, subject string) bool {
	if d.flags == nil {
		return true
	}
	return d.flags.Enabled(name, subject)
}

// Start 启动渠道异步 worker：Kafka 消费循环只负责落库/路由/WS 推送，渠道发送在独立
// 有界队列中执行，慢邮件/SMS/Webhook 不再阻塞 alert_event 消费与 offset 提交。
func (d *Dispatcher) Start(ctx context.Context, workers, queueSize int) {
	if workers <= 0 {
		workers = 4
	}
	if queueSize <= 0 {
		queueSize = 2048
	}
	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return
	}
	d.queue = make(chan dispatchJob, queueSize)
	d.started = true
	d.mu.Unlock()
	for i := 0; i < workers; i++ {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job := <-d.queue:
					d.Dispatch(job.ctx, job.delivery, job.ruleID, job.prefer)
				}
			}
		}()
	}
}

// DispatchAsync 非阻塞提交渠道发送任务；队列满时丢弃并记指标（告警已落库，渠道尽最大努力）。
func (d *Dispatcher) DispatchAsync(ctx context.Context, delivery *hqv1.AlertDelivery, ruleID string, prefer string) {
	d.mu.Lock()
	q := d.queue
	d.mu.Unlock()
	if q == nil { // 单测/未启动场景：保持原同步语义
		d.Dispatch(ctx, delivery, ruleID, prefer)
		return
	}
	select {
	case q <- dispatchJob{ctx: ctx, delivery: delivery, ruleID: ruleID, prefer: prefer}:
	default:
		d.queueFull.WithLabelValues().Inc()
		d.log.Warn("dispatch queue full, channel notification dropped", "event_id", delivery.EventId, "user_id", delivery.UserId)
	}
}

// Wait 等待异步队列 worker 退出（测试/优雅关闭用）。
func (d *Dispatcher) Wait() { d.wg.Wait() }

// Dispatch 对单用户单事件执行渠道决策与投递；渠道失败仅记日志/落库，
// 不向上返回错误（告警 WS 主链路不因渠道失败回滚，WS 投递由 InboxService 负责）。
// preferOverride：订阅级渠道偏好（alert_rule.channel_prefer，docs/10 §3.3），
// 空 = 继承 user_vip.channel_default。
func (d *Dispatcher) Dispatch(ctx context.Context, delivery *hqv1.AlertDelivery, ruleID string, preferOverride string) {
	vip, err := d.store.VipByID(ctx, delivery.UserId)
	if err != nil {
		d.log.Error("dispatch query vip failed", "user_id", delivery.UserId, "err", err)
		return
	}
	if vip == nil { // 无套餐记录：默认免费口径，仅邮件
		vip = &VipRow{PlanType: "free", ChannelDefault: "email"}
	}
	prefer := vip.ChannelDefault
	switch preferOverride { // 订阅级偏好覆盖用户默认（仅白名单值）
	case "sms", "email", "dd", "feishu":
		prefer = preferOverride
	}
	to, err := d.store.EmailOfUser(ctx, delivery.UserId)
	if err != nil {
		d.log.Error("dispatch query email failed", "user_id", delivery.UserId, "err", err)
		return
	}

	// 开发者 webhook 推送（docs/10 §6.3，B16-B 接线）：push_mode=webhook 且 hook_url 非空时
	// 独立于用户渠道偏好投递（开发者同时保留邮件等用户通道）。
	d.maybeWebhook(ctx, delivery, ruleID)

	smsAllowed := vip.AllowSMS && d.breaker.Allow(ctx, "sms", delivery.UserId)
	mailAllowed := d.breaker.Allow(ctx, "mail", delivery.UserId)

	msg := channel.OutboundMessage{
		UserID:  delivery.UserId,
		EventID: delivery.EventId,
		RuleID:  ruleID,
		Subject: fmt.Sprintf("【行情告警】%s %s", delivery.Market.String(), delivery.Symbol),
		Body: fmt.Sprintf("触发时间：%s\n标题：%s\n详情：%s\n",
			time.UnixMilli(delivery.TriggerTs).Format("2006-01-02 15:04:05"),
			delivery.Title, delivery.DetailJson),
		Recipient: to,
	}

	sendMail := func() {
		if !mailAllowed {
			d.degrad.WithLabelValues("mail_quota").Inc()
			return
		}
		d.send(ctx, "mail", d.mail, msg, true)
	}
	sendSMS := func() {
		phone, perr := d.store.PhoneOfUser(ctx, delivery.UserId)
		if perr != nil || phone == "" {
			d.degrad.WithLabelValues("sms_no_phone").Inc()
			return
		}
		// 短信通道独立构造：收件人为手机号，Body 为合法 JSON 模板参数（阿里云 TemplateParam）。
		smsMsg := channel.OutboundMessage{
			UserID:    delivery.UserId,
			EventID:   delivery.EventId,
			RuleID:    ruleID,
			Recipient: phone,
			Body:      smsTemplateParam(delivery),
		}
		d.send(ctx, "sms", d.sms, smsMsg, true)
	}

	switch prefer {
	case "sms":
		if smsAllowed {
			sendSMS()
			sendMail() // 邮件同步备份留存
		} else {
			reason := "sms_quota"
			if !vip.AllowSMS {
				reason = "plan_denied"
			}
			d.degrad.WithLabelValues(reason).Inc()
			sendMail() // 自动降级：仅邮件
		}
	case "dd", "feishu": // IM 群机器人（钉钉/飞书）：用户绑定 webhook，未绑定自动降级邮件
		bind := vip.DingtalkWebhook
		if prefer == "feishu" {
			bind = vip.FeishuWebhook
		}
		im := d.imSender(prefer, bind)
		if !d.flagEnabled("notify_im_dispatch", delivery.UserId) {
			d.degrad.WithLabelValues("feature_flag").Inc()
			d.log.Info("im dispatch disabled by feature flag, degraded to mail", "channel", prefer, "user_id", delivery.UserId)
			sendMail()
			return
		}
		if bind == "" || !d.breaker.Allow(ctx, prefer, delivery.UserId) {
			d.degrad.WithLabelValues("im_unbound_or_quota").Inc()
			sendMail()
			return
		}
		imDispatch := imMsg(msg)
		imDispatch.Recipient = bind // IM 出站目标 = 用户绑定 webhook（修复：原实现误用邮箱）
		d.send(ctx, prefer, im, imDispatch, true)
		sendMail() // 邮件同步备份留存
	default: // 优先邮件（含默认值）
		sendMail()
		if majorRate(delivery.DetailJson) >= d.cfg.MajorPct && smsAllowed {
			sendSMS() // 重大振幅补发短信
		}
	}
}

// smsTemplateParam 构造阿里云短信模板参数 JSON（合法 JSON，不含未转义文本）。
func smsTemplateParam(delivery *hqv1.AlertDelivery) string {
	b, err := json.Marshal(map[string]any{
		"symbol": delivery.Symbol,
		"title":  delivery.Title,
		"market": delivery.Market.String(),
	})
	if err != nil {
		return "{}"
	}
	return string(b)
}

// maybeWebhook 开发者 webhook 投递：签名 POST 事件 JSON 到 hook_url（2xx 成功，失败仅落库）。
// 事件契约（docs/10 §6.2/§6.3）：eventType=alarm_event + eventId/ruleId/userId/market/symbol/title/detail/triggerTs。
func (d *Dispatcher) maybeWebhook(ctx context.Context, delivery *hqv1.AlertDelivery, ruleID string) {
	if !d.flagEnabled("notify_webhook_dispatch", delivery.UserId) {
		d.degrad.WithLabelValues("feature_flag").Inc()
		return
	}
	dev, err := d.store.DeveloperByUser(ctx, delivery.UserId)
	if err != nil || dev == nil || dev.PushMode != "webhook" || dev.HookURL == "" {
		return
	}
	url, err := secretx.ValidateBaseURL(dev.HookURL) // 出站 URL 结构化 SSRF 校验（docs/11 §7.2）
	if err != nil {
		d.log.Warn("developer hook_url rejected", "user_id", delivery.UserId, "err", err)
		return
	}
	detail := json.RawMessage(delivery.DetailJson)
	if !json.Valid(detail) {
		detail = json.RawMessage("null")
	}
	body, err := json.Marshal(map[string]any{
		"eventType": "alarm_event",
		"eventId":   delivery.EventId,
		"ruleId":    ruleID,
		"userId":    delivery.UserId,
		"market":    delivery.Market.String(),
		"symbol":    delivery.Symbol,
		"title":     delivery.Title,
		"detail":    detail,
		"triggerTs": delivery.TriggerTs,
	})
	if err != nil {
		return
	}
	d.send(ctx, "webhook", channel.NewWebhookSender(channel.WebhookTarget{URL: url, AppSecret: dev.AppSecret}),
		channel.OutboundMessage{
			UserID: delivery.UserId, EventID: delivery.EventId, RuleID: ruleID,
			Recipient: url, Body: string(body),
		}, false)
}

// imSender 按渠道返回 IM webhook 发送器；bind 为空返回 unavailable（降级路径处理）。
func (d *Dispatcher) imSender(ch, bind string) channel.Sender {
	if bind == "" {
		return unavailable{name: ch}
	}
	if ch == "dd" {
		if d.dd == nil {
			return unavailable{name: ch}
		}
		return d.dd
	}
	if d.feishu == nil {
		return unavailable{name: ch}
	}
	return d.feishu
}

// imMsg IM 渠道出站：正文即出站文本（Recipient 承载用户绑定 webhook 由 IM 适配器解析）。
func imMsg(msg channel.OutboundMessage) channel.OutboundMessage {
	msg.Subject = "" // IM 无主题概念
	return msg
}

// send 单通道发送 + send_log；成功后 Confirm 熔断计数（仅 count=true 的主通道）。
// 失败按 3 次指数退避（200ms/500ms）重试；通道未配置/额度拒绝不重试。
func (d *Dispatcher) send(ctx context.Context, name string, s channel.Sender,
	msg channel.OutboundMessage, count bool) {
	var id string
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		id, err = s.Send(ctx, msg)
		if err == nil {
			break
		}
		if errors.Is(err, channel.ErrChannelUnavailable) || ctx.Err() != nil || attempt == 3 {
			break
		}
		d.retries.WithLabelValues(name).Inc()
		delay := time.Duration(attempt) * 250 * time.Millisecond
		select {
		case <-ctx.Done():
			attempt = 3
		case <-time.After(delay):
		}
	}
	if err == nil && count {
		d.breaker.Confirm(ctx, name, msg.UserID)
	}
	row := &SendLogRow{
		UserID: msg.UserID, RuleID: msg.RuleID, EventID: msg.EventID,
		Channel: name, Provider: s.Name(), Recipient: msg.Recipient,
		ProviderMsgID: id, Status: "SENT",
	}
	if err != nil {
		row.Status, row.Error = "FAIL", err.Error()
		d.failed.WithLabelValues(name).Inc()
	} else {
		d.sent.WithLabelValues(name).Inc()
	}
	if err := d.store.InsertSendLogs(ctx, []*SendLogRow{row}); err != nil {
		d.log.Error("insert send log failed", "event_id", msg.EventID, "err", err)
	}
}

// majorRate 从 DetailJson 提取 changeRate（Flink 触发快照字段，缺省 0）。
func majorRate(detailJSON string) float64 {
	var v struct {
		ChangeRate float64 `json:"changeRate"`
	}
	if err := json.Unmarshal([]byte(detailJSON), &v); err != nil {
		return 0
	}
	if v.ChangeRate < 0 {
		return -v.ChangeRate
	}
	return v.ChangeRate
}

// unavailable 未接入通道的占位实现（恒 ErrChannelUnavailable，触发降级）。
type unavailable struct{ name string }

func (u unavailable) Name() string { return u.name }

func (u unavailable) Send(context.Context, channel.OutboundMessage) (string, error) {
	return "", fmt.Errorf("%w: %s not configured", channel.ErrChannelUnavailable, u.name)
}

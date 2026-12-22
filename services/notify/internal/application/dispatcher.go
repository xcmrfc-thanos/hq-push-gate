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
	"strings"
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
	WebhookEndpointsByUser(ctx context.Context, userID string) ([]*WebhookEndpointRow, error)
}

// WebhookEndpointRow 用户多端点配置（user_webhook_endpoint，secret 已由存储层解密）。
type WebhookEndpointRow struct {
	ID                  string
	UserID              string
	Name                string
	EndpointType        string // webhook|feishu|dd|wecom
	URL                 string
	Secret              string
	TemplateBody        string
	TradingHoursOnly    int
	QuietHoursJSON      string // PG V6: {"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}；空/null=关闭
	BatchWindowSec      int    // PG V6: >0 时按 (user_id, endpoint_id) 聚合短窗口合并推送
	HealthStatus        string // PG V6: healthy|degraded
	ConsecutiveFailures int    // PG V6: 连续失败次数
	LastErrorAt         time.Time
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
	QuietHoursJSON  string // PG V6 用户级静默时段 JSON；空/null=关闭
	DailyPushLimit  int    // PG V6 每日推送上限（0=不限）
}

// SanitizeSendLogRecipient 剥离 IM 绑定值中的附加字段（|secret 或 |secret|keyword），
// 仅保留安全的目标地址，确保 notify_send_log.recipient 落库/导出不含明文加签密钥。
func SanitizeSendLogRecipient(recipient string) string {
	if i := strings.IndexByte(recipient, '|'); i >= 0 {
		return strings.TrimSpace(recipient[:i])
	}
	return recipient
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

// EndpointHealthStore 可选端点健康度持久化接口（PGStore 实现；无 DB 单测桩未实现时自动跳过）。
type EndpointHealthStore interface {
	RecordEndpointSuccess(ctx context.Context, endpointID string) error
	RecordEndpointFailure(ctx context.Context, endpointID string, consecutive int, degraded bool) error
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
	wecom   channel.Sender // 企业微信群机器人（单例复用，避免每告警泄漏 http.Client）
	breaker *channel.CircuitBreaker
	cfg     DispatchConfig
	flags   *featureflags.Set
	log     *slog.Logger

	sent    *prometheus.CounterVec
	failed  *prometheus.CounterVec
	degrad  *prometheus.CounterVec
	retries *prometheus.CounterVec

	skippedQuietHours *prometheus.CounterVec
	endpointDegraded  *prometheus.CounterVec

	digest *DigestManager
	now    func() time.Time

	healthMu       sync.Mutex
	healthFailures map[string]int

	queueFull *prometheus.CounterVec
	queue     chan dispatchJob
	wg        sync.WaitGroup
	started   bool
	mu        sync.Mutex
}

type dispatchJob struct {
	ctx             context.Context
	delivery        *hqv1.AlertDelivery
	ruleID          string
	prefer          string
	endpointIDsJSON string
}

func NewDispatcher(store DispatchStore, mail, sms channel.Sender, dd, feishu channel.Sender,
	breaker *channel.CircuitBreaker, cfg DispatchConfig, log *slog.Logger, m *obs.Metrics) *Dispatcher {
	if mail == nil {
		mail = unavailable{name: "mail"}
	}
	if sms == nil {
		sms = unavailable{name: "sms"}
	}
	d := &Dispatcher{
		store: store, mail: mail, sms: sms, dd: dd, feishu: feishu,
		wecom:   channel.NewIMSender("wecom"),
		breaker: breaker, cfg: cfg, log: log,
		now:               time.Now,
		sent:              m.Counter("notify_channel_sent_total", "通道发送成功数", "channel"),
		failed:            m.Counter("notify_channel_failed_total", "通道发送失败数", "channel"),
		degrad:            m.Counter("notify_channel_degraded_total", "短信降级邮件次数", "reason"),
		retries:           m.Counter("notify_channel_retries_total", "渠道发送重试次数", "channel"),
		skippedQuietHours: m.Counter("notify_skipped_quiet_hours_total", "静默时段跳过的外部渠道数", "scope"),
		endpointDegraded:  m.Counter("notify_endpoint_degraded_total", "外部端点连续失败降级次数"),
		queueFull:         m.Counter("notify_dispatch_queue_full_total", "渠道异步队列满丢事件数"),
		healthFailures:    make(map[string]int),
	}
	d.digest = newDigestManager(func(b *digestBucket) { d.flushDigestBucket(b) })
	return d
}

// WithClock 注入时钟（单测静默时段跨午夜判定）。
func (d *Dispatcher) WithClock(now func() time.Time) *Dispatcher {
	if now != nil {
		d.now = now
	}
	return d
}

func (d *Dispatcher) nowTime() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

// FlushDigest 强制 flush 所有待聚合端点摘要（停机 Drain 零丢弃）。
func (d *Dispatcher) FlushDigest() {
	if d.digest != nil {
		d.digest.FlushAll()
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
				case job := <-d.queue:
					d.DispatchWithEndpoints(job.ctx, job.delivery, job.ruleID, job.prefer, job.endpointIDsJSON)
				case <-ctx.Done():
					// 停机：用有界宽限上下文排空队列残留任务后再退出。
					d.drainQueue()
					return
				}
			}
		}()
	}
}

// dispatchDrainTimeout 停机排空队列的宽限时长（测试可覆盖）。
var dispatchDrainTimeout = 5 * time.Second

// drainQueue 使用独立有界宽限上下文处理 d.queue 中残留任务（不受已取消的消费 ctx 影响）。
func (d *Dispatcher) drainQueue() {
	ctx, cancel := context.WithTimeout(context.Background(), dispatchDrainTimeout)
	defer cancel()
	for {
		select {
		case job := <-d.queue:
			if ctx.Err() != nil {
				return
			}
			d.DispatchWithEndpoints(ctx, job.delivery, job.ruleID, job.prefer, job.endpointIDsJSON)
		default:
			return
		}
	}
}

// DispatchAsync 非阻塞提交渠道发送任务；队列满时丢弃并记指标（告警已落库，渠道尽最大努力）。
func (d *Dispatcher) DispatchAsync(ctx context.Context, delivery *hqv1.AlertDelivery, ruleID string, prefer string) {
	d.DispatchAsyncWithEndpoints(ctx, delivery, ruleID, prefer, "")
}

// DispatchAsyncWithEndpoints 非阻塞提交渠道发送任务（携带规则绑定端点白名单 JSON）。
func (d *Dispatcher) DispatchAsyncWithEndpoints(ctx context.Context, delivery *hqv1.AlertDelivery,
	ruleID string, prefer string, endpointIDsJSON string) {
	d.mu.Lock()
	q := d.queue
	d.mu.Unlock()
	if q == nil { // 单测/未启动场景：保持原同步语义
		d.DispatchWithEndpoints(ctx, delivery, ruleID, prefer, endpointIDsJSON)
		return
	}
	select {
	case q <- dispatchJob{ctx: ctx, delivery: delivery, ruleID: ruleID, prefer: prefer, endpointIDsJSON: endpointIDsJSON}:
	default:
		d.queueFull.WithLabelValues().Inc()
		d.log.Warn("dispatch queue full, channel notification dropped", "event_id", delivery.EventId, "user_id", delivery.UserId)
	}
}

// Wait 等待异步队列 worker 退出并强制 flush 聚合桶（测试/优雅关闭用）。
func (d *Dispatcher) Wait() {
	d.wg.Wait()
	d.FlushDigest()
}

// Dispatch 对单用户单事件执行渠道决策与投递；渠道失败仅记日志/落库，
// 不向上返回错误（告警 WS 主链路不因渠道失败回滚，WS 投递由 InboxService 负责）。
// preferOverride：订阅级渠道偏好（alert_rule.channel_prefer，docs/10 §3.3），
// 空 = 继承 user_vip.channel_default。
func (d *Dispatcher) Dispatch(ctx context.Context, delivery *hqv1.AlertDelivery, ruleID string, preferOverride string) {
	d.DispatchWithEndpoints(ctx, delivery, ruleID, preferOverride, "")
}

// DispatchWithEndpoints 在 Dispatch 基础上透传规则绑定的多端点白名单（alert_rule.endpoint_ids_json）。
func (d *Dispatcher) DispatchWithEndpoints(ctx context.Context, delivery *hqv1.AlertDelivery,
	ruleID string, preferOverride string, endpointIDsJSON string) {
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
	case "sms", "email", "dd", "feishu", "webhook", "wecom":
		prefer = preferOverride
	}
	// 用户级静默时段（PG V6 user_vip.quiet_hours_json）：静默期内跳过全部外部打扰渠道，
	// 但 alert-inbox 入库与 WS 推送已在 Inbox 链路完成，不受影响。
	if InQuietHours(vip.QuietHoursJSON, d.nowTime()) {
		d.skippedQuietHours.WithLabelValues("user").Inc()
		d.log.Info("skipped_quiet_hours: user quiet hours active, external channels skipped",
			"user_id", delivery.UserId, "event_id", delivery.EventId, "reason", "skipped_quiet_hours")
		return
	}
	to, err := d.store.EmailOfUser(ctx, delivery.UserId)
	if err != nil {
		d.log.Error("dispatch query email failed", "user_id", delivery.UserId, "err", err)
		return
	}

	// 多端点 Hook 推送（推送双轨合一）：优先 user_webhook_endpoint，未配置时回退开发者 hook_url。
	endpointPushed, endpointQuietSkipped := d.dispatchMultiEndpoints(ctx, delivery, ruleID, endpointIDsJSON, preferOverride)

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
	case "webhook", "wecom": // 多端点推送已在上方执行；未命中可用端点时降级邮件兜底
		if !endpointPushed {
			if endpointQuietSkipped {
				// 端点静默期命中：本轮外部打扰全部跳过（不降级邮件，避免绕过 DND）。
				return
			}
			d.degrad.WithLabelValues("endpoint_unbound_or_quota").Inc()
		}
		sendMail()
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
		target := imTargetFromBinding(bind)
		imDispatch.Recipient = target.URL // send_log 只记录安全 URL；密钥走结构化 IMTarget
		imDispatch.IMTarget = &target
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
func (d *Dispatcher) maybeWebhook(ctx context.Context, delivery *hqv1.AlertDelivery, ruleID string) bool {
	if !d.flagEnabled("notify_webhook_dispatch", delivery.UserId) {
		d.degrad.WithLabelValues("feature_flag").Inc()
		return false
	}
	dev, err := d.store.DeveloperByUser(ctx, delivery.UserId)
	if err != nil || dev == nil || dev.PushMode != "webhook" || dev.HookURL == "" {
		return false
	}
	url, err := secretx.ValidateBaseURL(dev.HookURL) // 出站 URL 结构化 SSRF 校验（docs/11 §7.2）
	if err != nil {
		d.log.Warn("developer hook_url rejected", "user_id", delivery.UserId, "err", err)
		return false
	}
	if !d.breaker.Allow(ctx, "webhook", delivery.UserId) {
		return false
	}
	body := d.alarmEventBody(delivery, ruleID)
	if body == nil {
		return false
	}
	d.send(ctx, "webhook", channel.NewWebhookSender(channel.WebhookTarget{URL: url, AppSecret: dev.AppSecret}),
		channel.OutboundMessage{
			UserID: delivery.UserId, EventID: delivery.EventId, RuleID: ruleID,
			Recipient: url, Body: string(body),
		}, true)
	return true
}

// dispatchMultiEndpoints 解析并投递用户多端点（webhook/feishu/dd/wecom），返回是否命中可用端点。
// 规则指定 endpoint_ids_json 时仅推送白名单内已启用端点；未指定时仅在 preferOverride=webhook/wecom
// 或开发者模式为 webhook 时推送全部已启用端点；用户未配置任何端点时兼容回退旧 hook_url。
func (d *Dispatcher) dispatchMultiEndpoints(ctx context.Context, delivery *hqv1.AlertDelivery,
	ruleID, endpointIDsJSON, preferOverride string) (pushed bool, quietSkipped bool) {
	if !d.flagEnabled("notify_webhook_dispatch", delivery.UserId) {
		d.degrad.WithLabelValues("feature_flag").Inc()
		return false, false
	}
	rows, err := d.store.WebhookEndpointsByUser(ctx, delivery.UserId)
	if err != nil {
		d.log.Error("query webhook endpoints failed", "user_id", delivery.UserId, "err", err)
		rows = nil
	}
	if len(rows) == 0 {
		return d.maybeWebhook(ctx, delivery, ruleID), false
	}
	explicit := strings.TrimSpace(endpointIDsJSON) != ""
	var allow map[string]bool
	if explicit {
		var ids []string
		if err := json.Unmarshal([]byte(endpointIDsJSON), &ids); err != nil {
			d.log.Warn("invalid endpoint_ids_json, skip endpoint dispatch", "rule_id", ruleID, "err", err)
			return false, false
		}
		allow = make(map[string]bool, len(ids))
		for _, id := range ids {
			if id = strings.TrimSpace(id); id != "" {
				allow[id] = true
			}
		}
	} else if preferOverride != "webhook" && preferOverride != "wecom" {
		dev, derr := d.store.DeveloperByUser(ctx, delivery.UserId)
		if derr != nil || dev == nil || dev.PushMode != "webhook" {
			return false, false
		}
	}
	triggerMs := delivery.TriggerTs
	if triggerMs <= 0 {
		triggerMs = time.Now().UnixMilli()
	}
	triggerText := time.UnixMilli(triggerMs).Format("2006-01-02 15:04:05")
	defaultText := fmt.Sprintf("【行情告警】%s %s\n触发时间：%s\n标题：%s\n详情：%s\n",
		delivery.Market.String(), delivery.Symbol, triggerText, delivery.Title, delivery.DetailJson)
	vars := map[string]string{
		"symbol":       delivery.Symbol,
		"market":       delivery.Market.String(),
		"title":        delivery.Title,
		"detail":       delivery.DetailJson,
		"trigger_time": triggerText,
	}
	pushed = false
	for _, ep := range rows {
		if ep == nil {
			continue
		}
		if allow != nil && !allow[ep.ID] {
			continue
		}
		if ep.TradingHoursOnly == 1 && !isMarketTradingHours(delivery.Market.String(), d.nowTime()) {
			continue
		}
		epType := strings.ToLower(strings.TrimSpace(ep.EndpointType))
		if epType == "" {
			epType = "webhook"
		}
		// 端点级静默时段（user_webhook_endpoint.quiet_hours_json）：仅跳过该端点，其余端点不受影响。
		if InQuietHours(ep.QuietHoursJSON, d.nowTime()) {
			quietSkipped = true
			d.skippedQuietHours.WithLabelValues("endpoint").Inc()
			d.log.Info("skipped_quiet_hours: endpoint quiet hours active, endpoint skipped",
				"user_id", delivery.UserId, "endpoint_id", ep.ID, "event_id", delivery.EventId, "reason", "skipped_quiet_hours")
			continue
		}
		rendered := defaultText
		if strings.TrimSpace(ep.TemplateBody) != "" {
			rendered = channel.RenderTemplate(ep.TemplateBody, vars)
		}
		if !d.breaker.Allow(ctx, epType, delivery.UserId) {
			d.degrad.WithLabelValues("endpoint_quota").Inc()
			continue
		}
		// 短窗口聚合合并推送：同一 (user_id, endpoint_id) 窗口内多条告警合并 1 条摘要。
		if ep.BatchWindowSec > 0 && ep.ID != "" {
			epCopy := *ep
			epCopy.EndpointType = epType
			d.enqueueDigest(delivery, ruleID, &epCopy, rendered)
			pushed = true
			continue
		}
		switch epType {
		case "webhook":
			safeURL, uerr := secretx.ValidateBaseURL(ep.URL)
			if uerr != nil {
				d.log.Warn("endpoint url rejected", "endpoint_id", ep.ID, "err", uerr)
				continue
			}
			body := rendered
			if !json.Valid([]byte(body)) {
				raw := d.alarmEventBody(delivery, ruleID)
				if raw == nil {
					continue
				}
				// 附上模板摘要，便于下游同时消费结构化字段与自定义文本
				var obj map[string]any
				if err := json.Unmarshal(raw, &obj); err == nil {
					obj["summary"] = rendered
					if b, merr := json.Marshal(obj); merr == nil {
						body = string(b)
					} else {
						body = string(raw)
					}
				} else {
					body = string(raw)
				}
			}
			d.sendTrackedEndpoint(ctx, ep, "webhook",
				channel.NewWebhookSender(channel.WebhookTarget{URL: safeURL, AppSecret: ep.Secret}),
				channel.OutboundMessage{
					UserID: delivery.UserId, EventID: delivery.EventId, RuleID: ruleID,
					Recipient: safeURL, Body: body,
				}, true)
			pushed = true
		case "feishu", "dd", "wecom":
			target := channel.IMTarget{URL: ep.URL, Secret: ep.Secret}
			sender := d.imSender(epType, target.URL)
			d.sendTrackedEndpoint(ctx, ep, epType, sender, channel.OutboundMessage{
				UserID: delivery.UserId, EventID: delivery.EventId, RuleID: ruleID,
				Recipient: target.URL, Body: rendered, IMTarget: &target,
			}, true)
			pushed = true
		default:
			d.log.Warn("unsupported endpoint type, skipped", "endpoint_id", ep.ID, "endpoint_type", epType)
		}
	}
	return pushed, quietSkipped
}

// alarmEventBody 构造开发者/端点 webhook 告警事件 JSON（invalid detail 降级 null）。
func (d *Dispatcher) alarmEventBody(delivery *hqv1.AlertDelivery, ruleID string) []byte {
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
		return nil
	}
	return body
}

// isMarketTradingHours 按市场时区判定交易时段（多市场门控，避免 A 股时段误杀港/美/加密）。
func isMarketTradingHours(market string, now time.Time) bool {
	switch strings.ToUpper(strings.TrimSpace(market)) {
	case "CRYPTO":
		return true
	case "HK":
		return inWindows(now.In(loadLoc("Asia/Hong_Kong", 8*3600)), [][4]int{{9, 30, 12, 0}, {13, 0, 16, 0}})
	case "US":
		return inWindows(now.In(loadLoc("America/New_York", -5*3600)), [][4]int{{9, 30, 16, 0}})
	default: // A_SHARE
		return inWindows(now.In(loadLoc("Asia/Shanghai", 8*3600)), [][4]int{{9, 25, 11, 30}, {13, 0, 15, 0}})
	}
}

func loadLoc(name string, fallbackOffset int) *time.Location {
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	return time.FixedZone(name, fallbackOffset)
}

func inWindows(t time.Time, windows [][4]int) bool {
	dow := t.Weekday()
	if dow == time.Saturday || dow == time.Sunday {
		return false
	}
	mins := t.Hour()*60 + t.Minute()
	for _, w := range windows {
		if mins >= w[0]*60+w[1] && mins <= w[2]*60+w[3] {
			return true
		}
	}
	return false
}

// imSender 按渠道返回 IM webhook 发送器；bind 为空返回 unavailable（降级路径处理）。
func (d *Dispatcher) imSender(ch, bind string) channel.Sender {
	if bind == "" {
		return unavailable{name: ch}
	}
	switch ch {
	case "dd":
		if d.dd == nil {
			return unavailable{name: ch}
		}
		return d.dd
	case "wecom":
		if d.wecom == nil {
			return unavailable{name: ch}
		}
		return d.wecom
	default:
		if d.feishu == nil {
			return unavailable{name: ch}
		}
		return d.feishu
	}
}

// imTargetFromBinding 将旧绑定串 URL[|secret][|keyword] 解析为结构化 IMTarget；
// 解析失败时至少剥离附加字段，绝不让含密钥的原始串进入日志/出站目标。
func imTargetFromBinding(bind string) channel.IMTarget {
	if target, err := channel.ParseIMBinding(bind); err == nil {
		return target
	}
	return channel.IMTarget{URL: SanitizeSendLogRecipient(bind)}
}

// imMsg IM 渠道出站：正文即出站文本（Recipient 承载用户绑定 webhook 由 IM 适配器解析）。
func imMsg(msg channel.OutboundMessage) channel.OutboundMessage {
	msg.Subject = "" // IM 无主题概念
	return msg
}

// send 单通道发送 + send_log；成功后 Confirm 熔断计数（仅 count=true 的主通道）。
// 失败按 3 次指数退避（200ms/500ms）重试；通道未配置/额度拒绝不重试。
func (d *Dispatcher) send(ctx context.Context, name string, s channel.Sender,
	msg channel.OutboundMessage, count bool) error {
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
		Channel: name, Provider: s.Name(), Recipient: SanitizeSendLogRecipient(msg.Recipient),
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
	return err
}

// sendTrackedEndpoint 外部端点发送 + 健康度统计（成功清零健康，连续失败 10 次置 degraded）。
func (d *Dispatcher) sendTrackedEndpoint(ctx context.Context, ep *WebhookEndpointRow, name string,
	s channel.Sender, msg channel.OutboundMessage, count bool) error {
	err := d.send(ctx, name, s, msg, count)
	d.recordEndpointHealth(ctx, ep, err)
	return err
}

const endpointDegradeThreshold = 10

// recordEndpointHealth 记录外部端点连续失败/成功：
//   - 成功：consecutive_failures=0 且 health_status='healthy'
//   - 连续失败 >= 10：health_status='degraded'、last_error_at=NOW()，并递增 notify_endpoint_degraded_total
//   - 无 DB 单测模式（store 未实现 EndpointHealthStore）自动跳过持久化，仅维护内存计数与指标。
func (d *Dispatcher) recordEndpointHealth(ctx context.Context, ep *WebhookEndpointRow, sendErr error) {
	if d == nil || ep == nil || strings.TrimSpace(ep.ID) == "" {
		return
	}
	hs, hasStore := d.store.(EndpointHealthStore)

	d.healthMu.Lock()
	streak, ok := d.healthFailures[ep.ID]
	if !ok {
		streak = ep.ConsecutiveFailures
	}
	var degraded, newlyDegraded bool
	if sendErr == nil {
		streak = 0
	} else {
		streak++
		degraded = streak >= endpointDegradeThreshold
		newlyDegraded = streak == endpointDegradeThreshold
	}
	d.healthFailures[ep.ID] = streak
	d.healthMu.Unlock()

	// 健康度持久化使用独立短超时上下文，避免消费 ctx 取消导致状态丢失。
	hctx := context.Background()
	if ctx != nil && ctx.Err() == nil {
		hctx = ctx
	}
	hctx, cancel := context.WithTimeout(hctx, 3*time.Second)
	defer cancel()
	if hasStore {
		var herr error
		if sendErr == nil {
			herr = hs.RecordEndpointSuccess(hctx, ep.ID)
		} else {
			herr = hs.RecordEndpointFailure(hctx, ep.ID, streak, degraded)
		}
		if herr != nil {
			d.log.Warn("update endpoint health failed", "endpoint_id", ep.ID, "err", herr)
		}
	}
	if newlyDegraded {
		d.endpointDegraded.WithLabelValues().Inc()
		errText := ""
		if sendErr != nil {
			errText = sendErr.Error()
		}
		d.log.Warn("endpoint degraded after consecutive failures",
			"endpoint_id", ep.ID, "user_id", ep.UserID, "consecutive_failures", streak,
			"health_status", "degraded", "err", errText)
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

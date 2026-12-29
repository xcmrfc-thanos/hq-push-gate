package application

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/featureflags"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/domain"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

const defaultDispatchJobTimeout = 15 * time.Second

// dispatchDrainTimeout 停机排空队列的宽限时长（单测可覆盖）。
var dispatchDrainTimeout = 5 * time.Second

// Dispatcher 外部通知渠道投递协调器：管理异步 worker 池、组装装饰器管线并按用户/规则偏好编排投递。
type Dispatcher struct {
	store    DispatchStore
	registry *channel.SenderRegistry
	breaker  *channel.CircuitBreaker
	cfg      DispatchConfig
	flags    *featureflags.Set
	log      *slog.Logger
	renderer *domain.TemplateRenderer
	digest   *DigestManager
	pipeline DeliveryHandler

	sent              *prometheus.CounterVec
	failed            *prometheus.CounterVec
	degrad            *prometheus.CounterVec
	retries           *prometheus.CounterVec
	skippedQuietHours *prometheus.CounterVec
	endpointDegraded  *prometheus.CounterVec
	queueFull         *prometheus.CounterVec

	now   func() time.Time
	queue chan dispatchJob
	wg    sync.WaitGroup

	mu      sync.Mutex
	started bool
}

type dispatchJob struct {
	ctx             context.Context
	delivery        *hqv1.AlertDelivery
	ruleID          string
	prefer          string
	endpointIDsJSON string
}

// NewDispatcher 构造基于 SenderRegistry 与完整装饰器管线的投递协调器。
func NewDispatcher(store DispatchStore, registry *channel.SenderRegistry, breaker *channel.CircuitBreaker,
	cfg DispatchConfig, log *slog.Logger, m *obs.Metrics) *Dispatcher {
	if registry == nil {
		registry = channel.NewSenderRegistry()
	}
	if _, ok := registry.Get("mail"); !ok {
		registry.Register("mail", channel.NewUnavailableSender("mail"))
	}
	if _, ok := registry.Get("sms"); !ok {
		registry.Register("sms", channel.NewUnavailableSender("sms"))
	}
	if _, ok := registry.Get("webhook"); !ok {
		registry.Register("webhook", channel.NewWebhookSender(channel.WebhookTarget{}))
	}
	if _, ok := registry.Get("wecom"); !ok {
		registry.Register("wecom", channel.NewIMSender("wecom"))
	}
	if cfg.JobTimeout <= 0 {
		cfg.JobTimeout = defaultDispatchJobTimeout
	}
	if log == nil {
		log = slog.Default()
	}
	d := &Dispatcher{
		store:             store,
		registry:          registry,
		breaker:           breaker,
		cfg:               cfg,
		log:               log,
		renderer:          domain.NewTemplateRenderer(),
		now:               time.Now,
		sent:              m.Counter("notify_channel_sent_total", "通道发送成功数", "channel"),
		failed:            m.Counter("notify_channel_failed_total", "通道发送失败数", "channel"),
		degrad:            m.Counter("notify_channel_degraded_total", "渠道降级或额度拦截次数", "reason"),
		retries:           m.Counter("notify_channel_retries_total", "渠道发送重试次数", "channel"),
		skippedQuietHours: m.Counter("notify_skipped_quiet_hours_total", "静默时段跳过的外部渠道数", "scope"),
		endpointDegraded:  m.Counter("notify_endpoint_degraded_total", "外部端点连续失败降级次数"),
		queueFull:         m.Counter("notify_dispatch_queue_full_total", "渠道异步队列满丢事件数"),
	}
	d.digest = newDigestManager(func(b *digestBucket) { d.flushDigestBucket(b) })
	d.rebuildPipeline()
	return d
}

func (d *Dispatcher) rebuildPipeline() {
	quota := NewQuotaGuard(d.breaker, d.store, d.degrad, d.nowTime)
	d.pipeline = Chain(
		NewRegistryDeliverer(d.registry),
		quota.Wrap,
		QuietHoursFilter(d.nowTime, d.skippedQuietHours, d.log),
		DigestBatcher(d.digest),
		SendAuditDecorator(d.store, d.registry, d.sent, d.failed, d.log),
		HealthTracker(d.store, d.endpointDegraded, d.log),
		RetryPolicy(d.retries),
	)
}

// WithClock 注入时钟函数（用于单测验证静默时段与交易时段边界）。
func (d *Dispatcher) WithClock(now func() time.Time) *Dispatcher {
	if now != nil {
		d.now = now
	}
	return d
}

// WithFeatureFlags 注入灰度特性开关集合（参见 docs/ops/deploy/feature-flags.md）。
func (d *Dispatcher) WithFeatureFlags(f *featureflags.Set) *Dispatcher {
	d.flags = f
	return d
}

func (d *Dispatcher) nowTime() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

func (d *Dispatcher) flagEnabled(name, subject string) bool {
	if d.flags == nil {
		return true
	}
	return d.flags.Enabled(name, subject)
}

// Start 启动有界异步投递 worker 池；收到停机取消后自动排空残留队列。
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
					d.runJob(job, d.cfg.JobTimeout)
				case <-ctx.Done():
					d.drainQueue()
					return
				}
			}
		}()
	}
}

func (d *Dispatcher) runJob(job dispatchJob, timeout time.Duration) {
	base := job.ctx
	if base == nil {
		base = context.Background()
	}
	runCtx, cancel := context.WithTimeout(base, timeout)
	defer cancel()
	d.Dispatch(runCtx, job.delivery, job.ruleID, job.prefer, job.endpointIDsJSON)
}

func (d *Dispatcher) drainQueue() {
	deadline := time.Now().Add(dispatchDrainTimeout)
	for {
		select {
		case job := <-d.queue:
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return
			}
			timeout := d.cfg.JobTimeout
			if remaining < timeout {
				timeout = remaining
			}
			d.runJob(job, timeout)
		default:
			return
		}
	}
}

// DispatchAsync 非阻塞提交外部渠道异步投递任务；通过 context.WithoutCancel 剥离调用方取消信号
// 并保留 W3C 链路追踪上下文，确保停机 Drain 期间已入队任务仍可按单任务超时完成投递。
func (d *Dispatcher) DispatchAsync(ctx context.Context, delivery *hqv1.AlertDelivery, ruleID, prefer, endpointIDsJSON string) {
	detached := context.Background()
	if ctx != nil {
		detached = context.WithoutCancel(ctx)
	}
	d.mu.Lock()
	q := d.queue
	d.mu.Unlock()
	if q == nil {
		d.runJob(dispatchJob{ctx: detached, delivery: delivery, ruleID: ruleID, prefer: prefer, endpointIDsJSON: endpointIDsJSON}, d.cfg.JobTimeout)
		return
	}
	select {
	case q <- dispatchJob{ctx: detached, delivery: delivery, ruleID: ruleID, prefer: prefer, endpointIDsJSON: endpointIDsJSON}:
	default:
		d.queueFull.WithLabelValues().Inc()
		d.log.Warn("dispatch queue full, channel notification dropped", "event_id", delivery.EventId, "user_id", delivery.UserId)
	}
}

// FlushDigest 强制刷出全部待发送聚合桶（停机 Drain 零丢弃）。
func (d *Dispatcher) FlushDigest() {
	if d.digest != nil {
		d.digest.FlushAll()
	}
}

// Wait 等待异步 worker 全部退出并刷出残留聚合摘要。
func (d *Dispatcher) Wait() {
	d.wg.Wait()
	if d.digest != nil {
		d.digest.Stop()
	}
}

// DeliverDirect 同步复用 Dispatcher 共享投递管线（配额、审计、重试），供策略雷达等外部同步推送复用。
func (d *Dispatcher) DeliverDirect(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error) {
	if req == nil {
		return DeliveryResult{}, nil
	}
	return d.pipeline.Deliver(ctx, req)
}

// Dispatch 对单用户单条告警执行渠道偏好决策与外部投递；失败仅记录审计日志，不阻塞主链路。
func (d *Dispatcher) Dispatch(ctx context.Context, delivery *hqv1.AlertDelivery, ruleID, preferOverride, endpointIDsJSON string) {
	vip, err := d.store.VipByID(ctx, delivery.UserId)
	if err != nil {
		d.log.Error("dispatch query vip failed", "user_id", delivery.UserId, "err", err)
		return
	}
	if vip == nil {
		vip = &VipRow{PlanType: "free", ChannelDefault: "email"}
	}
	prefer := normalizePrefer(vip.ChannelDefault)
	if override := normalizePrefer(preferOverride); override != "" {
		prefer = override
	}
	if domain.InQuietHours(vip.QuietHoursJSON, d.nowTime()) {
		d.skippedQuietHours.WithLabelValues("user").Inc()
		d.log.Info("skipped_quiet_hours: user quiet hours active, external channels skipped",
			"user_id", delivery.UserId, "event_id", delivery.EventId, "scope", "user")
		return
	}

	var (
		contactLoaded bool
		emailLoaded   bool
		phoneLoaded   bool
		cachedEmail   string
		cachedPhone   string
		contactErr    error
	)
	loadContact := func() error {
		if contactLoaded {
			return contactErr
		}
		contactLoaded = true
		if cs, ok := d.store.(ContactStore); ok {
			cachedEmail, cachedPhone, contactErr = cs.ContactOfUser(ctx, delivery.UserId)
			emailLoaded = true
			phoneLoaded = true
		}
		return contactErr
	}
	getEmail := func() (string, error) {
		if err := loadContact(); err != nil {
			return "", err
		}
		if !emailLoaded {
			emailLoaded = true
			var eerr error
			cachedEmail, eerr = d.store.EmailOfUser(ctx, delivery.UserId)
			if eerr != nil {
				return "", eerr
			}
		}
		return cachedEmail, nil
	}
	getPhone := func() (string, error) {
		if err := loadContact(); err != nil {
			return "", err
		}
		if !phoneLoaded {
			phoneLoaded = true
			var perr error
			cachedPhone, perr = d.store.PhoneOfUser(ctx, delivery.UserId)
			if perr != nil {
				return "", perr
			}
		}
		return cachedPhone, nil
	}

	sendMail := func() {
		to, err := getEmail()
		if err != nil {
			d.log.Error("dispatch query email failed", "user_id", delivery.UserId, "err", err)
			return
		}
		mailMsg := channel.OutboundMessage{
			UserID:  delivery.UserId,
			EventID: delivery.EventId,
			RuleID:  ruleID,
			Subject: fmt.Sprintf("【行情告警】%s %s", delivery.Market.String(), delivery.Symbol),
			Body: fmt.Sprintf("触发时间：%s\n标题：%s\n详情：%s\n",
				time.UnixMilli(delivery.TriggerTs).Format("2006-01-02 15:04:05"),
				delivery.Title, delivery.DetailJson),
			Recipient: to,
		}
		_, _ = d.pipeline.Deliver(ctx, &DeliveryRequest{
			Channel: "mail", CountQuota: true, Vip: vip, Message: mailMsg,
		})
	}
	sendSMS := func() {
		if !vip.AllowSMS {
			d.degrad.WithLabelValues("plan_denied").Inc()
			return
		}
		phone, perr := getPhone()
		if perr != nil || phone == "" {
			d.degrad.WithLabelValues("sms_no_phone").Inc()
			return
		}
		_, _ = d.pipeline.Deliver(ctx, &DeliveryRequest{
			Channel: "sms", CountQuota: true, Vip: vip,
			Message: channel.OutboundMessage{
				UserID: delivery.UserId, EventID: delivery.EventId, RuleID: ruleID,
				Recipient: phone, Body: smsTemplateParam(delivery),
			},
		})
	}

	endpointPushed, endpointQuietSkipped := d.dispatchMultiEndpoints(ctx, delivery, vip, ruleID, endpointIDsJSON, prefer)

	switch prefer {
	case "sms":
		if vip.AllowSMS {
			sendSMS()
		} else {
			d.degrad.WithLabelValues("plan_denied").Inc()
		}
		sendMail()
	case "webhook", "wecom":
		if endpointPushed || endpointQuietSkipped {
			return
		}
		d.degrad.WithLabelValues("endpoint_unbound_or_quota").Inc()
		sendMail()
	case "dingtalk", "feishu":
		if !d.flagEnabled("notify_im_dispatch", delivery.UserId) {
			d.degrad.WithLabelValues("feature_flag").Inc()
			sendMail()
			return
		}
		if !endpointPushed {
			if endpointQuietSkipped {
				return
			}
			d.degrad.WithLabelValues("im_unbound_or_quota").Inc()
			sendMail()
			return
		}
		sendMail()
	default:
		sendMail()
		if majorRate(delivery.DetailJson) >= d.cfg.MajorPct && vip.AllowSMS {
			sendSMS()
		}
	}
}

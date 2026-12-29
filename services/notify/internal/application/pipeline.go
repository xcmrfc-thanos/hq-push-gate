package application

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

const (
	endpointDegradeThreshold = 10
	defaultMaxRetryAttempts  = 3
	quotaMemMaxEntries       = 10000
)

// DeliveryRequest 单次外部渠道投递上下文，沿装饰器管线逐层流转。
type DeliveryRequest struct {
	Channel    string
	CountQuota bool
	Message    channel.OutboundMessage
	Endpoint   *WebhookEndpointRow
	Vip        *VipRow
	DigestItem *DigestItem
	FlushNow   bool
	CheckUserQ bool // 是否在 QuietHoursFilter 中检查用户级静默时段
}

// DeliveryResult 单次投递管线执行结果。
type DeliveryResult struct {
	ProviderMsgID string
	Skipped       bool
	SkipReason    string
	QueuedDigest  bool
}

// DeliveryHandler 外部渠道投递管线统一处理器接口。
type DeliveryHandler interface {
	Deliver(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error)
}

// DeliveryHandlerFunc 函数适配器，便于组合无状态处理器。
type DeliveryHandlerFunc func(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error)

// Deliver 执行函数式投递处理器。
func (f DeliveryHandlerFunc) Deliver(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error) {
	return f(ctx, req)
}

// DeliveryMiddleware 投递装饰器构造函数。
type DeliveryMiddleware func(next DeliveryHandler) DeliveryHandler

// Chain 按声明顺序串联装饰器（首项最先接收请求，末项紧邻终态发送器）。
func Chain(terminal DeliveryHandler, mws ...DeliveryMiddleware) DeliveryHandler {
	h := terminal
	for i := len(mws) - 1; i >= 0; i-- {
		if mws[i] != nil {
			h = mws[i](h)
		}
	}
	return h
}

// RegistryDeliverer 管线终点：通过 SenderRegistry 定位具体渠道策略并发送。
type RegistryDeliverer struct {
	registry *channel.SenderRegistry
}

// NewRegistryDeliverer 创建基于渠道策略注册表的终态投递器。
func NewRegistryDeliverer(registry *channel.SenderRegistry) *RegistryDeliverer {
	return &RegistryDeliverer{registry: registry}
}

// Deliver 按 req.Channel 查找策略执行发送；未注册渠道返回 ErrChannelUnavailable。
func (r *RegistryDeliverer) Deliver(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error) {
	if r == nil || r.registry == nil {
		return DeliveryResult{}, fmt.Errorf("%w: sender registry not initialized", channel.ErrChannelUnavailable)
	}
	sender, ok := r.registry.Get(req.Channel)
	if !ok || sender == nil {
		return DeliveryResult{}, fmt.Errorf("%w: %s not registered", channel.ErrChannelUnavailable, req.Channel)
	}
	msgID, err := sender.Send(ctx, req.Message)
	return DeliveryResult{ProviderMsgID: msgID}, err
}

// QuotaGuard 装饰器：强制校验渠道成本熔断额度与用户每日推送上限（user_vip.daily_push_limit）。
type QuotaGuard struct {
	breaker *channel.CircuitBreaker
	store   DispatchStore
	degrad  *prometheus.CounterVec
	now     func() time.Time

	mu        sync.Mutex
	memDay    string
	memCounts map[string]int64
}

// NewQuotaGuard 创建配额与成本熔断守卫装饰器。
func NewQuotaGuard(breaker *channel.CircuitBreaker, store DispatchStore, degrad *prometheus.CounterVec, now func() time.Time) *QuotaGuard {
	return &QuotaGuard{
		breaker:   breaker,
		store:     store,
		degrad:    degrad,
		now:       now,
		memCounts: make(map[string]int64),
	}
}

// NewDirectPipeline 构造同步直发管线（配额守卫 → 审计日志 → 重试策略 → 渠道注册表），
// 供策略雷达等无静默/聚合需求的同步投递复用 Dispatcher 共享路径。
func NewDirectPipeline(
	auditStore SendLogWriter,
	registry *channel.SenderRegistry,
	breaker *channel.CircuitBreaker,
	log *slog.Logger,
) DeliveryHandler {
	quota := NewQuotaGuard(breaker, nil, nil, time.Now)
	return Chain(
		NewRegistryDeliverer(registry),
		quota.Wrap,
		SendAuditDecorator(auditStore, registry, nil, nil, log),
		RetryPolicy(nil),
	)
}

// Wrap 将配额检查与成功记账包装在下游处理器外层。
func (g *QuotaGuard) Wrap(next DeliveryHandler) DeliveryHandler {
	return DeliveryHandlerFunc(func(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error) {
		if req.FlushNow {
			res, err := next.Deliver(ctx, req)
			if err == nil && req.CountQuota && g.breaker != nil {
				g.breaker.Confirm(ctx, req.Channel, req.Message.UserID)
			}
			return res, err
		}

		if g.breaker != nil && !g.breaker.Allow(ctx, req.Channel, req.Message.UserID) {
			reason := req.Channel + "_quota"
			if req.Endpoint != nil {
				reason = "endpoint_quota"
			}
			g.incDegrad(reason)
			return DeliveryResult{Skipped: true, SkipReason: reason}, nil
		}

		reservedDaily := false
		if req.Vip != nil && req.Vip.DailyPushLimit > 0 && req.Message.UserID != "" {
			if !g.acquireUserDaily(ctx, req.Message.UserID, req.Vip.DailyPushLimit) {
				g.incDegrad("user_daily_limit")
				return DeliveryResult{Skipped: true, SkipReason: "user_daily_limit"}, nil
			}
			reservedDaily = true
		}

		res, err := next.Deliver(ctx, req)
		if res.Skipped {
			if reservedDaily {
				g.releaseUserDaily(ctx, req.Message.UserID)
			}
			return res, err
		}
		if err == nil && !res.QueuedDigest && req.CountQuota && g.breaker != nil {
			g.breaker.Confirm(ctx, req.Channel, req.Message.UserID)
		}
		return res, err
	})
}

func (g *QuotaGuard) incDegrad(reason string) {
	if g.degrad != nil {
		g.degrad.WithLabelValues(reason).Inc()
	}
}

var cstZone = time.FixedZone("CST", 8*3600)

func (g *QuotaGuard) currentTime() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *QuotaGuard) acquireUserDaily(ctx context.Context, userID string, limit int) bool {
	if g.breaker != nil && g.breaker.HasRedis() {
		allowed, err := g.breaker.AcquireUserDaily(ctx, userID, limit)
		if err == nil {
			return allowed
		}
	}
	nowCST := g.currentTime().In(cstZone)
	dayStart := time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), 0, 0, 0, 0, cstZone)
	if ds, ok := g.store.(DailyPushStore); ok && ds != nil {
		if count, err := ds.CountUserDailySent(ctx, userID, dayStart); err == nil {
			return count < int64(limit)
		}
	}
	today := nowCST.Format("20060102")
	dayKey := userID + ":" + today
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.memDay != today {
		clear(g.memCounts)
		g.memDay = today
	}
	if g.memCounts[dayKey] >= int64(limit) {
		return false
	}
	if _, exists := g.memCounts[dayKey]; !exists && len(g.memCounts) >= quotaMemMaxEntries {
		for k := range g.memCounts {
			delete(g.memCounts, k)
			break
		}
	}
	g.memCounts[dayKey]++
	return true
}

func (g *QuotaGuard) releaseUserDaily(ctx context.Context, userID string) {
	if g.breaker != nil && g.breaker.HasRedis() {
		g.breaker.ReleaseUserDaily(ctx, userID)
		return
	}
	if _, ok := g.store.(DailyPushStore); ok {
		return
	}
	today := g.currentTime().In(cstZone).Format("20060102")
	dayKey := userID + ":" + today
	g.mu.Lock()
	if g.memDay == today && g.memCounts[dayKey] > 0 {
		g.memCounts[dayKey]--
	}
	g.mu.Unlock()
}

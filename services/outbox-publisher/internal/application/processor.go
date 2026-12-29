// Package application 编排 outbox 事件策略分发、状态回写与后台轮询/清理任务。
package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/outbox-publisher/internal/domain"
)

// OutboxStore 定义 outbox 持久化状态回写与轮询清理端口。
type OutboxStore interface {
	ClaimPending(ctx context.Context, limit, maxRetry int) ([]*domain.OutboxRow, error)
	MarkPublished(ctx context.Context, id string, expected time.Time) (bool, error)
	MarkFailed(ctx context.Context, id string, expected time.Time, reason string, next time.Time) (bool, error)
	MarkDeferred(ctx context.Context, id string, expected time.Time, reason string, next time.Time) (bool, error)
	MarkDead(ctx context.Context, id string, expected time.Time, reason string) (bool, error)
	CleanupBefore(ctx context.Context, before time.Time, limit int) (int64, error)
}

// BatchOutboxStore 可选批量已发布状态回写端口。
type BatchOutboxStore interface {
	MarkPublishedBatch(ctx context.Context, ids []string, expected []time.Time) (int64, error)
}

// RulePublisher 定义 rule_bcast 广播发布端口。
type RulePublisher interface {
	PublishRule(ctx context.Context, msg *hqv1.RuleMsg) error
}

// BatchRulePublisher 可选批量规则广播发布端口。
type BatchRulePublisher interface {
	PublishRules(ctx context.Context, msgs []*hqv1.RuleMsg) error
}

// NotifyCleaner 定义 notify 用户数据清理端口。
type NotifyCleaner interface {
	Configured() bool
	DeleteUserData(ctx context.Context, userID string) error
}

// EventHandler 定义按事件类型注册的策略处理器接口。
type EventHandler interface {
	Handle(ctx context.Context, row *domain.OutboxRow) error
	Breaker() *resilience.Breaker
	Action() string
}

// Hooks 聚合处理器对外暴露的指标观测回调。
type Hooks struct {
	OnPublished  func()
	OnFailure    func()
	OnDead       func()
	OnStaleWrite func()
}

// RuleEventHandler 处理 RULE_UPSERT 与 RULE_DELETE 事件并发布至 Kafka rule_bcast。
type RuleEventHandler struct {
	publisher RulePublisher
	breaker   *resilience.Breaker
	exec      *resilience.Executor
}

// NewRuleEventHandler 构造带熔断执行器的规则事件策略处理器。
func NewRuleEventHandler(publisher RulePublisher, breaker *resilience.Breaker) *RuleEventHandler {
	return &RuleEventHandler{
		publisher: publisher,
		breaker:   breaker,
		exec:      resilience.NewExecutor(0, breaker),
	}
}

// Handle 解码规则载荷并通过熔断执行器发布到 rule_bcast。
func (h *RuleEventHandler) Handle(ctx context.Context, row *domain.OutboxRow) error {
	msg, err := domain.BuildRuleMsg(row)
	if err != nil {
		return &domain.PoisonError{Err: err}
	}
	if h.publisher == nil {
		return errors.New("rule publisher not configured")
	}
	return h.exec.DoSync(ctx, func(cctx context.Context) error {
		return h.publisher.PublishRule(cctx, msg)
	})
}

// HandleBatch 在单次熔断执行器调用下批量发布规则消息至 rule_bcast。
func (h *RuleEventHandler) HandleBatch(ctx context.Context, msgs []*hqv1.RuleMsg) error {
	if len(msgs) == 0 {
		return nil
	}
	if h.publisher == nil {
		return errors.New("rule publisher not configured")
	}
	if bp, ok := h.publisher.(BatchRulePublisher); ok {
		return h.exec.DoSync(ctx, func(cctx context.Context) error {
			return bp.PublishRules(cctx, msgs)
		})
	}
	return h.exec.DoSync(ctx, func(cctx context.Context) error {
		for _, msg := range msgs {
			if err := h.publisher.PublishRule(cctx, msg); err != nil {
				return err
			}
		}
		return nil
	})
}

// Breaker 返回 Kafka 发布熔断器。
func (h *RuleEventHandler) Breaker() *resilience.Breaker { return h.breaker }

// Action 返回规则事件日志动作标识。
func (h *RuleEventHandler) Action() string { return "rule_bcast" }

// UserDataDeleteHandler 处理 USER_DATA_DELETE 事件并调用 notify 内部清理接口。
type UserDataDeleteHandler struct {
	cleaner NotifyCleaner
	breaker *resilience.Breaker
	exec    *resilience.Executor
}

// NewUserDataDeleteHandler 构造带熔断执行器的用户数据清理策略处理器。
func NewUserDataDeleteHandler(cleaner NotifyCleaner, breaker *resilience.Breaker) *UserDataDeleteHandler {
	return &UserDataDeleteHandler{
		cleaner: cleaner,
		breaker: breaker,
		exec:    resilience.NewExecutor(0, breaker),
	}
}

// Handle 解码 user_id 并通过熔断执行器调用 notify 删除用户数据。
func (h *UserDataDeleteHandler) Handle(ctx context.Context, row *domain.OutboxRow) error {
	userID, err := domain.ExtractUserDataDeleteUserID(row)
	if err != nil {
		return &domain.PoisonError{Err: err}
	}
	if h.cleaner == nil {
		return errors.New("notify cleaner not configured")
	}
	return h.exec.DoSync(ctx, func(cctx context.Context) error {
		return h.cleaner.DeleteUserData(cctx, userID)
	})
}

// Breaker 返回 notify 清理熔断器。
func (h *UserDataDeleteHandler) Breaker() *resilience.Breaker { return h.breaker }

// Action 返回用户数据清理日志动作标识。
func (h *UserDataDeleteHandler) Action() string { return "user_data_delete" }

// EventProcessor 基于策略表分发 outbox 事件并执行乐观锁状态回写。
type EventProcessor struct {
	store        OutboxStore
	log          *slog.Logger
	handlers     map[string]EventHandler
	pollInterval time.Duration
	hooks        Hooks
}

// NewEventProcessor 创建注册了 RULE_UPSERT / RULE_DELETE / USER_DATA_DELETE 策略表的事件处理器。
func NewEventProcessor(
	store OutboxStore,
	log *slog.Logger,
	handlers map[string]EventHandler,
	pollInterval time.Duration,
	hooks Hooks,
) *EventProcessor {
	cloned := make(map[string]EventHandler, len(handlers))
	for k, v := range handlers {
		cloned[k] = v
	}
	return &EventProcessor{
		store:        store,
		log:          log,
		handlers:     cloned,
		pollInterval: pollInterval,
		hooks:        hooks,
	}
}

// DefaultHandlers 构造 outbox-publisher 标准事件策略映射。
func DefaultHandlers(
	publisher RulePublisher,
	kafkaBreaker *resilience.Breaker,
	cleaner NotifyCleaner,
	notifyBreaker *resilience.Breaker,
) map[string]EventHandler {
	ruleHandler := NewRuleEventHandler(publisher, kafkaBreaker)
	userDeleteHandler := NewUserDataDeleteHandler(cleaner, notifyBreaker)
	return map[string]EventHandler{
		domain.EventTypeRuleUpsert:     ruleHandler,
		domain.EventTypeRuleDelete:     ruleHandler,
		domain.EventTypeUserDataDelete: userDeleteHandler,
	}
}

// WriteBackContext 构造状态回写 context：脱离父取消但保留 trace 等上下文值，并设 3s 超时上限。
func WriteBackContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
}

// BreakerOpenDelay 计算熔断器开路后的延迟重试间隔，确保覆盖冷却窗口。
func BreakerOpenDelay(b *resilience.Breaker, pollInterval time.Duration) time.Duration {
	delay := pollInterval
	if b != nil {
		if openTimeout := b.Config().OpenTimeout; openTimeout > delay {
			delay = openTimeout
		}
	}
	if delay <= 0 {
		delay = 5 * time.Second
	}
	return delay
}

// ProcessBatch 批量处理 outbox 事件：将连续的 RULE_UPSERT/RULE_DELETE 行合并为单次 Kafka 批量发布与单次 PG 批量状态回写，
// 其余事件逐条交由 Process 处理。
func (p *EventProcessor) ProcessBatch(ctx context.Context, rows []*domain.OutboxRow) {
	for i := 0; i < len(rows); {
		row := rows[i]
		if row == nil {
			i++
			continue
		}
		if !isRuleOutboxEvent(row.EventType) {
			p.Process(ctx, row)
			i++
			continue
		}
		j := i + 1
		for j < len(rows) && rows[j] != nil && isRuleOutboxEvent(rows[j].EventType) {
			j++
		}
		if j-i == 1 {
			p.Process(ctx, row)
			i = j
			continue
		}
		p.processRuleRun(ctx, rows[i:j])
		i = j
	}
}

func isRuleOutboxEvent(eventType string) bool {
	return eventType == domain.EventTypeRuleUpsert || eventType == domain.EventTypeRuleDelete
}

func (p *EventProcessor) processRuleRun(ctx context.Context, run []*domain.OutboxRow) {
	handler, ok := p.handlers[domain.EventTypeRuleUpsert]
	ruleHandler, isRuleHandler := handler.(*RuleEventHandler)
	if !ok || !isRuleHandler || p.handlers[domain.EventTypeRuleDelete] != handler {
		for _, row := range run {
			p.Process(ctx, row)
		}
		return
	}
	batchCtx, _ := obs.EnsureTrace(ctx)
	traceLog := obs.LoggerWithTrace(batchCtx, p.logger())
	validRows := make([]*domain.OutboxRow, 0, len(run))
	msgs := make([]*hqv1.RuleMsg, 0, len(run))
	for _, row := range run {
		msg, err := domain.BuildRuleMsg(row)
		if err != nil {
			p.markPoisonDead(batchCtx, traceLog, row, err)
			continue
		}
		validRows = append(validRows, row)
		msgs = append(msgs, msg)
	}
	if len(validRows) == 0 {
		return
	}
	if err := ruleHandler.HandleBatch(batchCtx, msgs); err != nil {
		for _, row := range validRows {
			p.handleFailure(batchCtx, traceLog, row, err, ruleHandler.Breaker(), ruleHandler.Action())
		}
		return
	}
	for range validRows {
		p.incPublished()
	}
	p.writeBackPublishedBatch(batchCtx, validRows)
}

func (p *EventProcessor) writeBackPublishedBatch(ctx context.Context, rows []*domain.OutboxRow) {
	bs, ok := p.store.(BatchOutboxStore)
	if !ok {
		for _, row := range rows {
			p.writeBack(ctx, "published", row.ID, func(wbCtx context.Context) (bool, error) {
				return p.store.MarkPublished(wbCtx, row.ID, row.UpdatedAt)
			})
		}
		return
	}
	ids := make([]string, len(rows))
	expected := make([]time.Time, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
		expected[i] = r.UpdatedAt
	}
	wbCtx, cancel := WriteBackContext(ctx)
	defer cancel()
	affected, err := bs.MarkPublishedBatch(wbCtx, ids, expected)
	if err != nil {
		obs.LoggerWithTrace(ctx, p.logger()).Error("outbox batch state write failed", "op", "published", "count", len(rows), "err", err)
		return
	}
	stale := len(rows) - int(affected)
	if stale > 0 {
		for range stale {
			if p.hooks.OnStaleWrite != nil {
				p.hooks.OnStaleWrite()
			}
		}
		obs.LoggerWithTrace(ctx, p.logger()).Warn("outbox batch state write partial: lease lost",
			"op", "published", "expected", len(rows), "updated", affected)
	}
}

// Process 按事件类型查找策略执行投递，并根据结果回写 PUBLISHED / PENDING / FAILED 状态。
func (p *EventProcessor) Process(ctx context.Context, row *domain.OutboxRow) {
	if row == nil {
		return
	}
	rowCtx, _ := obs.EnsureTrace(ctx)
	traceLog := obs.LoggerWithTrace(rowCtx, p.logger())
	handler, ok := p.handlers[row.EventType]
	if !ok {
		p.markPoisonDead(rowCtx, traceLog, row, fmt.Errorf("unknown event type: %s", row.EventType))
		return
	}
	err := handler.Handle(rowCtx, row)
	if err == nil {
		p.incPublished()
		p.writeBack(rowCtx, "published", row.ID, func(wbCtx context.Context) (bool, error) {
			return p.store.MarkPublished(wbCtx, row.ID, row.UpdatedAt)
		})
		return
	}
	var poison *domain.PoisonError
	if errors.As(err, &poison) {
		p.markPoisonDead(rowCtx, traceLog, row, poison.Err)
		return
	}
	p.handleFailure(rowCtx, traceLog, row, err, handler.Breaker(), handler.Action())
}

func (p *EventProcessor) logger() *slog.Logger {
	if p.log != nil {
		return p.log
	}
	return slog.Default()
}

func (p *EventProcessor) incPublished() {
	if p.hooks.OnPublished != nil {
		p.hooks.OnPublished()
	}
}

func (p *EventProcessor) incFailure() {
	if p.hooks.OnFailure != nil {
		p.hooks.OnFailure()
	}
}

func (p *EventProcessor) incDead() {
	if p.hooks.OnDead != nil {
		p.hooks.OnDead()
	}
}

func (p *EventProcessor) writeBack(ctx context.Context, op, id string, fn func(context.Context) (bool, error)) {
	wbCtx, cancel := WriteBackContext(ctx)
	defer cancel()
	ok, err := fn(wbCtx)
	if err != nil {
		obs.LoggerWithTrace(ctx, p.logger()).Error("outbox state write failed", "op", op, "id", id, "err", err)
		return
	}
	if !ok {
		if p.hooks.OnStaleWrite != nil {
			p.hooks.OnStaleWrite()
		}
		obs.LoggerWithTrace(ctx, p.logger()).Warn("outbox state write skipped: lease lost", "op", op, "id", id)
	}
}

func (p *EventProcessor) handleFailure(
	ctx context.Context,
	traceLog *slog.Logger,
	row *domain.OutboxRow,
	err error,
	breaker *resilience.Breaker,
	action string,
) {
	p.incFailure()
	switch domain.ClassifyFailure(err, row.RetryCount) {
	case domain.FailureBreakerOpen:
		delay := BreakerOpenDelay(breaker, p.pollInterval)
		next := time.Now().Add(delay)
		traceLog.Warn(action+" deferred: breaker open",
			"id", row.ID, "retry_count", row.RetryCount,
			"delay", delay, "next_retry_at", next.Format(time.RFC3339), "err", err)
		p.writeBack(ctx, "deferred", row.ID, func(wbCtx context.Context) (bool, error) {
			return p.store.MarkDeferred(wbCtx, row.ID, row.UpdatedAt, err.Error(), next)
		})
	case domain.FailureDead:
		traceLog.Error(action+" failed: retry limit exceeded",
			"id", row.ID, "retry_count", row.RetryCount, "err", err)
		p.incDead()
		p.writeBack(ctx, "dead", row.ID, func(wbCtx context.Context) (bool, error) {
			return p.store.MarkDead(wbCtx, row.ID, row.UpdatedAt, err.Error())
		})
	default:
		traceLog.Error(action+" failed",
			"id", row.ID, "retry_count", row.RetryCount, "err", err)
		next := time.Now().Add(domain.RetryBackoff(row.RetryCount))
		p.writeBack(ctx, "failed", row.ID, func(wbCtx context.Context) (bool, error) {
			return p.store.MarkFailed(wbCtx, row.ID, row.UpdatedAt, err.Error(), next)
		})
	}
}

func (p *EventProcessor) markPoisonDead(ctx context.Context, traceLog *slog.Logger, row *domain.OutboxRow, perr error) {
	p.incDead()
	traceLog.Error("poison outbox payload; mark dead", "id", row.ID, "err", perr)
	p.writeBack(ctx, "dead", row.ID, func(wbCtx context.Context) (bool, error) {
		return p.store.MarkDead(wbCtx, row.ID, row.UpdatedAt, "decode payload: "+perr.Error())
	})
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/outbox-publisher/internal/repository"
)

const eventTypeUserDataDelete = "USER_DATA_DELETE"

type outboxStore interface {
	MarkPublished(ctx context.Context, id string, expected time.Time) (bool, error)
	MarkFailed(ctx context.Context, id string, expected time.Time, reason string, next time.Time) (bool, error)
	MarkDeferred(ctx context.Context, id string, expected time.Time, reason string, next time.Time) (bool, error)
	MarkDead(ctx context.Context, id string, expected time.Time, reason string) (bool, error)
}

type eventProcessor struct {
	store         outboxStore
	log           *slog.Logger
	kafkaBreaker  *resilience.Breaker
	notifyBreaker *resilience.Breaker
	notify        *notifyClient
	publishRule   func(ctx context.Context, msg *hqv1.RuleMsg) error
	pollInterval  time.Duration

	onPublished  func()
	onFailure    func()
	onDead       func()
	onStaleWrite func()
}

func (p *eventProcessor) logger() *slog.Logger {
	if p.log != nil {
		return p.log
	}
	return slog.Default()
}

func (p *eventProcessor) incPublished() {
	if p.onPublished != nil {
		p.onPublished()
	}
}

func (p *eventProcessor) incFailure() {
	if p.onFailure != nil {
		p.onFailure()
	}
}

func (p *eventProcessor) incDead() {
	if p.onDead != nil {
		p.onDead()
	}
}

func (p *eventProcessor) writeBack(ctx context.Context, op, id string, fn func(context.Context) (bool, error)) {
	wbCtx, cancel := writeBackContext(ctx)
	defer cancel()
	ok, err := fn(wbCtx)
	if err != nil {
		p.logger().Error("outbox state write failed", "op", op, "id", id, "err", err)
		return
	}
	if !ok {
		if p.onStaleWrite != nil {
			p.onStaleWrite()
		}
		p.logger().Warn("outbox state write skipped: lease lost", "op", op, "id", id)
	}
}

// process 按事件类型分发：USER_DATA_DELETE 调用 notify 清理，其余保持原 rule_bcast 发布逻辑。
func (p *eventProcessor) process(ctx context.Context, row *repository.OutboxRow) {
	if row == nil {
		return
	}
	rowCtx, traceID := obs.EnsureTrace(ctx)
	traceLog := obs.LoggerWithTrace(rowCtx, p.logger())
	if row.EventType == eventTypeUserDataDelete {
		p.processUserDataDelete(rowCtx, traceLog, traceID, row)
		return
	}
	p.processRule(rowCtx, traceLog, traceID, row)
}

func (p *eventProcessor) processRule(ctx context.Context, traceLog *slog.Logger, traceID string, row *repository.OutboxRow) {
	msg, perr := buildRuleMsg(row)
	if perr != nil {
		p.markPoisonDead(ctx, traceLog, traceID, row, perr)
		return
	}
	if err := p.kafkaBreaker.Do(ctx, func(cctx context.Context) error {
		return p.publishRule(cctx, msg)
	}); err != nil {
		p.handleFailure(ctx, traceLog, traceID, row, err, p.kafkaBreaker,
			"publish rule_bcast failed", "rule_bcast")
		return
	}
	p.incPublished()
	p.writeBack(ctx, "published", row.ID, func(wbCtx context.Context) (bool, error) {
		return p.store.MarkPublished(wbCtx, row.ID, row.UpdatedAt)
	})
}

func (p *eventProcessor) processUserDataDelete(ctx context.Context, traceLog *slog.Logger, traceID string, row *repository.OutboxRow) {
	userID, perr := extractUserDataDeleteUserID(row)
	if perr != nil {
		p.markPoisonDead(ctx, traceLog, traceID, row, perr)
		return
	}
	if err := p.notifyBreaker.Do(ctx, func(cctx context.Context) error {
		return p.notify.DeleteUserData(cctx, userID)
	}); err != nil {
		p.handleFailure(ctx, traceLog, traceID, row, err, p.notifyBreaker,
			"delete notify user data failed", "user_data_delete")
		return
	}
	p.incPublished()
	p.writeBack(ctx, "published", row.ID, func(wbCtx context.Context) (bool, error) {
		return p.store.MarkPublished(wbCtx, row.ID, row.UpdatedAt)
	})
}

func (p *eventProcessor) handleFailure(ctx context.Context, traceLog *slog.Logger, traceID string,
	row *repository.OutboxRow, err error, breaker *resilience.Breaker, logMsg, action string) {
	p.incFailure()
	switch classifyPublishFailure(err, row.RetryCount) {
	case publishFailureBreakerOpen:
		// 熔断器开路：释放回 PENDING 并延迟到冷却期结束，不递增 retry_count。
		delay := breakerOpenDelay(breaker, p.pollInterval)
		next := time.Now().Add(delay)
		traceLog.Warn(action+" deferred: breaker open",
			"trace_id", traceID, "id", row.ID, "retry_count", row.RetryCount,
			"delay", delay, "next_retry_at", next.Format(time.RFC3339), "err", err)
		p.writeBack(ctx, "deferred", row.ID, func(wbCtx context.Context) (bool, error) {
			return p.store.MarkDeferred(wbCtx, row.ID, row.UpdatedAt, err.Error(), next)
		})
	case publishFailureDead:
		traceLog.Error(logMsg,
			"trace_id", traceID, "id", row.ID, "retry_count", row.RetryCount, "err", err)
		p.incDead()
		p.writeBack(ctx, "dead", row.ID, func(wbCtx context.Context) (bool, error) {
			return p.store.MarkDead(wbCtx, row.ID, row.UpdatedAt, err.Error())
		})
	default:
		traceLog.Error(logMsg,
			"trace_id", traceID, "id", row.ID, "retry_count", row.RetryCount, "err", err)
		backoff := retryBackoff(row.RetryCount)
		next := time.Now().Add(backoff)
		p.writeBack(ctx, "failed", row.ID, func(wbCtx context.Context) (bool, error) {
			return p.store.MarkFailed(wbCtx, row.ID, row.UpdatedAt, err.Error(), next)
		})
	}
}

func (p *eventProcessor) markPoisonDead(ctx context.Context, traceLog *slog.Logger, traceID string, row *repository.OutboxRow, perr error) {
	p.incDead()
	traceLog.Error("poison outbox payload; mark dead",
		"trace_id", traceID, "id", row.ID, "err", perr)
	p.writeBack(ctx, "dead", row.ID, func(wbCtx context.Context) (bool, error) {
		return p.store.MarkDead(wbCtx, row.ID, row.UpdatedAt, "decode payload: "+perr.Error())
	})
}

func retryBackoff(retryCount int) time.Duration {
	return time.Duration(1<<min(retryCount, 5)) * 10 * time.Second // 10s/20s/40s/80s/160s/320s 封顶
}

func extractUserDataDeleteUserID(r *repository.OutboxRow) (string, error) {
	var p struct {
		UserID string `json:"user_id"`
	}
	if err := json.Unmarshal([]byte(r.Payload), &p); err != nil {
		return "", err
	}
	userID := strings.TrimSpace(p.UserID)
	if userID == "" {
		return "", errors.New("missing user_id")
	}
	return userID, nil
}

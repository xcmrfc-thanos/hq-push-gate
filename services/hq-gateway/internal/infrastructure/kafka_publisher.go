// Package infrastructure 提供 hq-gateway 基础设施适配器：Kafka 行情发布器与内置行情源注册装配。
package infrastructure

import (
	"context"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

// KafkaTickPublisher 将领域 Tick 编码为 protobuf 契约消息并写入 tick_raw 主题（分区键 market:symbol）。
type KafkaTickPublisher struct {
	w    *kafkax.Writer
	exec *resilience.Executor
}

// NewKafkaTickPublisher 创建基于 Kafka Writer 的行情发布器。
func NewKafkaTickPublisher(w *kafkax.Writer) *KafkaTickPublisher {
	return &KafkaTickPublisher{w: w}
}

// WithExecutor 注入韧性执行器（超时与熔断保护，规范见 docs/architecture/07-adr.md）。
func (p *KafkaTickPublisher) WithExecutor(exec *resilience.Executor) *KafkaTickPublisher {
	p.exec = exec
	return p
}

func (p *KafkaTickPublisher) toProto(t *domain.Tick, traceID string) *hqv1.Tick {
	return &hqv1.Tick{
		TraceId:     traceID,
		Market:      hqv1.Market(t.Market),
		Symbol:      t.Symbol,
		Exchange:    t.Exchange,
		TimestampMs: t.TimestampMS,
		LastPrice:   t.LastPrice,
		Open:        t.Open,
		High:        t.High,
		Low:         t.Low,
		PreClose:    t.PreClose,
		Volume:      t.Volume,
		Amount:      t.Amount,
	}
}

// PublishTick 发布单条行情到 tick_raw 主题（走同步超时快速路径）。
func (p *KafkaTickPublisher) PublishTick(ctx context.Context, t *domain.Tick) error {
	traceID := t.TraceId
	if traceID == "" {
		traceID = obs.TraceFromCtx(ctx)
	}
	return p.exec.DoSync(ctx, func(cctx context.Context) error {
		return p.w.PublishProto(cctx, contract.TopicTickRaw, t.Key(), p.toProto(t, traceID))
	})
}

// PublishTicks 批量发布多条行情到 tick_raw 主题（单次 Kafka WriteMessages 往返，走同步超时快速路径）。
func (p *KafkaTickPublisher) PublishTicks(ctx context.Context, ticks []*domain.Tick) error {
	recs := make([]kafkax.ProtoRecord, 0, len(ticks))
	ctxTraceID := obs.TraceFromCtx(ctx)
	for _, t := range ticks {
		traceID := t.TraceId
		if traceID == "" {
			traceID = ctxTraceID
		}
		recs = append(recs, kafkax.ProtoRecord{Key: t.Key(), Msg: p.toProto(t, traceID)})
	}
	return p.exec.DoSync(ctx, func(cctx context.Context) error {
		return p.w.PublishProtoBatch(cctx, contract.TopicTickRaw, recs)
	})
}

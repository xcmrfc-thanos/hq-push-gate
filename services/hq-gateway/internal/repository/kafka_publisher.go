// Package repository 基础设施适配器：Kafka 生产（tick_raw）。
package repository

import (
	"context"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

// KafkaTickPublisher 将领域 Tick 转为 protobuf 契约消息并写入 tick_raw（key=market:symbol）。
type KafkaTickPublisher struct {
	w       *kafkax.Writer
	breaker *resilience.Breaker
}

func NewKafkaTickPublisher(w *kafkax.Writer) *KafkaTickPublisher {
	return &KafkaTickPublisher{w: w}
}

// WithBreaker 注入 Kafka 发布熔断/超时保护（docs/13 §三）。
func (p *KafkaTickPublisher) WithBreaker(b *resilience.Breaker) *KafkaTickPublisher {
	p.breaker = b
	return p
}

func (p *KafkaTickPublisher) do(ctx context.Context, fn func(context.Context) error) error {
	if p.breaker == nil {
		return fn(ctx)
	}
	return p.breaker.Do(ctx, fn)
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

func (p *KafkaTickPublisher) PublishTick(ctx context.Context, t *domain.Tick) error {
	traceID := t.TraceId
	if traceID == "" {
		traceID = obs.TraceFromCtx(ctx)
	}
	return p.do(ctx, func(cctx context.Context) error {
		return p.w.PublishProto(cctx, contract.TopicTickRaw, t.Key(), p.toProto(t, traceID))
	})
}

// PublishTicks 批量发布一批 tick（一次 kafka WriteMessages）。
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
	return p.do(ctx, func(cctx context.Context) error {
		return p.w.PublishProtoBatch(cctx, contract.TopicTickRaw, recs)
	})
}

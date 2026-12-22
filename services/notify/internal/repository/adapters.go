package repository

import (
	"context"
	"strconv"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

func formatSlot(slot uint32) string { return strconv.FormatUint(uint64(slot), 10) }

// alertStore 适配 PGStore -> application.Store。
type alertStore struct{ m *PGStore }

func NewAlertStore(m *PGStore) application.Store { return &alertStore{m: m} }

func (a *alertStore) RuleByID(ctx context.Context, id string) (*application.RuleRow, error) {
	r, err := a.m.RuleByID(ctx, id)
	if err != nil || r == nil {
		return nil, err
	}
	return &application.RuleRow{
		ID: r.ID, UserID: r.UserID, Market: r.Market, Symbol: r.Symbol,
		ChannelPrefer:   r.ChannelPrefer, // 订阅级渠道偏好（docs/10 §3.3），丢失会导致降级决策失效
		EndpointIDsJSON: r.EndpointIDsJSON,
		Once:            r.Once, // condition once=true：随 RuleByID 一并返回，消除重复查询
	}, nil
}

func (a *alertStore) InsertAlertRecords(ctx context.Context, records []*domain.AlertRecord) (int64, error) {
	return a.m.InsertAlertRecords(ctx, records)
}

// InsertAlertRecordsAndDisableOnce 同一事务内完成落库 + once 规则停用（避免瞬时失败重试丢外发通知）。
func (a *alertStore) InsertAlertRecordsAndDisableOnce(ctx context.Context, records []*domain.AlertRecord, ruleID string) (int64, error) {
	return a.m.InsertAlertRecordsAndDisableOnce(ctx, records, ruleID)
}

func (a *alertStore) MarkSent(ctx context.Context, ids []string) error {
	return a.m.MarkSent(ctx, ids)
}

// kafkaPublisher 适配 kafkax.Writer -> application.Publisher（ws_push 槽位 key）。
type kafkaPublisher struct {
	w       *kafkax.Writer
	breaker *resilience.Breaker
}

func NewKafkaPublisher(w *kafkax.Writer) application.Publisher { return &kafkaPublisher{w: w} }

// NewKafkaPublisherWithBreaker 带 Kafka 发布熔断/超时保护（docs/13 §三）。
func NewKafkaPublisherWithBreaker(w *kafkax.Writer, b *resilience.Breaker) application.Publisher {
	return &kafkaPublisher{w: w, breaker: b}
}

// ruleBcastPublisher 适配 kafkax.Writer -> transport.RuleBcastPublisher（退订撤销规则）。
type ruleBcastPublisher struct {
	w       *kafkax.Writer
	breaker *resilience.Breaker
}

func NewRuleBcastPublisher(w *kafkax.Writer) *ruleBcastPublisher { return &ruleBcastPublisher{w: w} }

// WithBreaker 注入 Kafka 发布熔断/超时保护。
func (p *ruleBcastPublisher) WithBreaker(b *resilience.Breaker) *ruleBcastPublisher {
	p.breaker = b
	return p
}

func (p *ruleBcastPublisher) PublishRuleDelete(ctx context.Context, msg *hqv1.RuleMsg) error {
	if p.breaker != nil {
		return p.breaker.Do(ctx, func(cctx context.Context) error {
			return p.w.PublishProto(cctx, contract.TopicRuleBcast, msg.RuleId, msg)
		})
	}
	return p.w.PublishProto(ctx, contract.TopicRuleBcast, msg.RuleId, msg)
}

func (p *kafkaPublisher) PublishAlert(ctx context.Context, gatewayID string, slot uint32, d *hqv1.AlertDelivery) error {
	msg := &hqv1.WsPushMsg{
		GatewayId:   gatewayID,
		GatewaySlot: slot,
		TraceId:     d.GetTraceId(),
		Payload:     &hqv1.WsPushMsg_Alert{Alert: d},
	}
	if p.breaker != nil {
		return p.breaker.Do(ctx, func(cctx context.Context) error {
			return p.w.PublishProto(cctx, contract.TopicWsPush, formatSlot(slot), msg)
		})
	}
	return p.w.PublishProto(ctx, contract.TopicWsPush, formatSlot(slot), msg)
}

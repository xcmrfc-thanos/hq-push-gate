package repository

import (
	"context"
	"strconv"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

func formatSlot(slot uint32) string { return strconv.FormatUint(uint64(slot), 10) }

type alertStore struct{ m *PGStore }

// NewAlertStore 将 PGStore 适配为 application.Store 接口。
func NewAlertStore(m *PGStore) application.Store { return &alertStore{m: m} }

func (a *alertStore) RuleByID(ctx context.Context, id string) (*application.RuleRow, error) {
	r, err := a.m.RuleByID(ctx, id)
	if err != nil || r == nil {
		return nil, err
	}
	return &application.RuleRow{
		ID:              r.ID,
		UserID:          r.UserID,
		Market:          r.Market,
		Symbol:          r.Symbol,
		ChannelPrefer:   r.ChannelPrefer,
		EndpointIDsJSON: r.EndpointIDsJSON,
		Once:            r.Once,
	}, nil
}

func (a *alertStore) DisableOnceRule(ctx context.Context, id string) error {
	return a.m.DisableOnceRule(ctx, id)
}

func (a *alertStore) InsertAlertRecords(ctx context.Context, records []*domain.AlertRecord) (int64, error) {
	return a.m.InsertAlertRecords(ctx, records)
}

func (a *alertStore) InsertAlertRecordsAndDisableOnce(ctx context.Context, records []*domain.AlertRecord, ruleID string) (int64, error) {
	return a.m.InsertAlertRecordsAndDisableOnce(ctx, records, ruleID)
}

func (a *alertStore) MarkSent(ctx context.Context, ids []string) error {
	return a.m.MarkSent(ctx, ids)
}

type kafkaPublisher struct {
	w    *kafkax.Writer
	exec *resilience.Executor
}

// NewKafkaPublisher 创建无熔断保护的 ws_push 发布适配器。
func NewKafkaPublisher(w *kafkax.Writer) application.Publisher { return &kafkaPublisher{w: w} }

// NewKafkaPublisherWithBreaker 创建带韧性执行器熔断保护的 ws_push 发布适配器。
func NewKafkaPublisherWithBreaker(w *kafkax.Writer, b *resilience.Breaker) application.Publisher {
	var exec *resilience.Executor
	if b != nil {
		exec = resilience.NewExecutor(0, b)
	}
	return &kafkaPublisher{w: w, exec: exec}
}

func (p *kafkaPublisher) PublishAlert(ctx context.Context, gatewayID string, slot uint32, d *hqv1.AlertDelivery) error {
	msg := &hqv1.WsPushMsg{
		GatewayId:   gatewayID,
		GatewaySlot: slot,
		TraceId:     d.GetTraceId(),
		Payload:     &hqv1.WsPushMsg_Alert{Alert: d},
	}
	return p.exec.Do(ctx, func(cctx context.Context) error {
		return p.w.PublishProto(cctx, contract.TopicWsPush, formatSlot(slot), msg)
	})
}

// RuleBcastPublisher 面向 rule_bcast 的规则撤销事件发布适配器。
type RuleBcastPublisher struct {
	w    *kafkax.Writer
	exec *resilience.Executor
}

// NewRuleBcastPublisher 创建 rule_bcast 发布适配器。
func NewRuleBcastPublisher(w *kafkax.Writer) *RuleBcastPublisher { return &RuleBcastPublisher{w: w} }

// WithBreaker 注入 Kafka 熔断器并封装为 resilience.Executor。
func (p *RuleBcastPublisher) WithBreaker(b *resilience.Breaker) *RuleBcastPublisher {
	if b != nil {
		p.exec = resilience.NewExecutor(0, b)
	}
	return p
}

// PublishRuleDelete 发布单条规则删除事件至 rule_bcast。
func (p *RuleBcastPublisher) PublishRuleDelete(ctx context.Context, msg *hqv1.RuleMsg) error {
	return p.exec.Do(ctx, func(cctx context.Context) error {
		return p.w.PublishProto(cctx, contract.TopicRuleBcast, msg.RuleId, msg)
	})
}

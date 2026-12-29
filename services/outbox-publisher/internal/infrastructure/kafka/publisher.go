// Package kafka 提供将规则事件发布至 Kafka rule_bcast 主题的适配器。
package kafka

import (
	"context"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
)

// RulePublisher 通过共享 kafkax.Writer 向单分区 rule_bcast 广播规则变更。
type RulePublisher struct {
	writer *kafkax.Writer
}

// NewRulePublisher 创建规则事件 Kafka 发布适配器。
func NewRulePublisher(writer *kafkax.Writer) *RulePublisher {
	return &RulePublisher{writer: writer}
}

// PublishRule 以空分区键将规则消息写入 rule_bcast 主题。
func (p *RulePublisher) PublishRule(ctx context.Context, msg *hqv1.RuleMsg) error {
	return p.writer.PublishProto(ctx, contract.TopicRuleBcast, "", msg)
}

// PublishRules 批量将规则消息写入 rule_bcast 主题，避免逐条同步等待 broker ack。
func (p *RulePublisher) PublishRules(ctx context.Context, msgs []*hqv1.RuleMsg) error {
	if len(msgs) == 0 {
		return nil
	}
	if len(msgs) == 1 {
		return p.PublishRule(ctx, msgs[0])
	}
	recs := make([]kafkax.ProtoRecord, len(msgs))
	for i, msg := range msgs {
		recs[i] = kafkax.ProtoRecord{Key: "", Msg: msg}
	}
	return p.writer.PublishProtoBatch(ctx, contract.TopicRuleBcast, recs)
}

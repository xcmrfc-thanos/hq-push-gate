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

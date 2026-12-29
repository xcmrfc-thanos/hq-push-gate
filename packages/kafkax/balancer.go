package kafkax

import (
	"strconv"
	"strings"

	"github.com/segmentio/kafka-go"

	"github.com/hqpush/gate/packages/contract"
)

// SlotAwareBalancer ws_push 专用分区器：仅 ws_push topic 且 key 为合法槽位号时精确写入对应分区，
// 其余 topic/key 一律按 FNV-1a 哈希（等价 kafka.Hash 的默认行为）。
//
// 注意：kafka-go writer 传给 Balance 的是"分区 ID 列表"（0..n-1），不是分区数；
// 此处要求 topic 精确匹配 ws_push，并按分区 ID 列表校验槽位边界。
type SlotAwareBalancer struct{ fallback kafka.Balancer }

// NewSlotAwareBalancer 创建 ws_push 槽位感知分区器实例。
func NewSlotAwareBalancer() *SlotAwareBalancer { return &SlotAwareBalancer{fallback: &kafka.Hash{}} }

// Balance 为 ws_push 按槽位号直达目标分区，其余消息回退至 FNV-1a 哈希分区。
func (b *SlotAwareBalancer) Balance(msg kafka.Message, partitions ...int) int {
	if msg.Topic == contract.TopicWsPush && len(partitions) > 0 {
		if slot, err := strconv.ParseUint(strings.TrimSpace(string(msg.Key)), 10, 32); err == nil && int(slot) < len(partitions) {
			for _, p := range partitions {
				if int(slot) == p {
					return p
				}
			}
		}
	}
	return b.fallback.Balance(msg, partitions...)
}

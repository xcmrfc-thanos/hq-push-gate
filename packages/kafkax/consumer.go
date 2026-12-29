package kafkax

import (
	"context"
	"log/slog"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/hqpush/gate/packages/obs"
)

const (
	consumerBackoffInitial = 200 * time.Millisecond
	consumerBackoffMax     = 5 * time.Second
)

// DLQWriter 死信投递抽象（*Writer 天然实现该接口，便于业务侧注入测试替身）。
type DLQWriter interface {
	DeadLetterWithErr(ctx context.Context, srcTopic string, key, payload []byte, reason string) error
}

// MessageReader 最小 Kafka 消息拉取与位移提交抽象（*kafka.Reader 天然实现该接口，
// 便于调用方与单测通过 WithMessageReader 注入替身而无需重复消费循环）。
type MessageReader interface {
	FetchMessage(context.Context) (kafka.Message, error)
	CommitMessages(context.Context, ...kafka.Message) error
}

// ConsumerBuilder Kafka 消费者构建器（支持指数退避、消息重试、死信投递与可选自动提交）。
type ConsumerBuilder struct {
	reader     MessageReader
	log        *slog.Logger
	minBackoff time.Duration
	maxBackoff time.Duration
	dlq        DLQWriter
	maxRetries int
	autoCommit bool
}

// NewConsumerBuilder 创建带默认指数退避（200ms→5s）的消费者构建器。
func NewConsumerBuilder(reader *kafka.Reader, log *slog.Logger) *ConsumerBuilder {
	b := &ConsumerBuilder{
		log:        log,
		minBackoff: consumerBackoffInitial,
		maxBackoff: consumerBackoffMax,
	}
	if reader != nil {
		b.reader = reader
	}
	return b
}

// WithMessageReader 注入自定义消息读取器（覆盖构造时传入的 *kafka.Reader）；传入 nil 时忽略。
func (b *ConsumerBuilder) WithMessageReader(r MessageReader) *ConsumerBuilder {
	if !isNilReader(r) {
		b.reader = r
	}
	return b
}

// WithBackoff 设置拉取/重试的初始与最大指数退避时长。
func (b *ConsumerBuilder) WithBackoff(min, max time.Duration) *ConsumerBuilder {
	if min > 0 {
		b.minBackoff = min
	}
	if max > 0 {
		b.maxBackoff = max
	}
	if b.maxBackoff < b.minBackoff {
		b.maxBackoff = b.minBackoff
	}
	return b
}

// WithDLQ 配置消息重试耗尽后的死信投递写入器；为 nil 时不投递死信。
func (b *ConsumerBuilder) WithDLQ(dlqWriter DLQWriter) *ConsumerBuilder {
	if !isNilDLQ(dlqWriter) {
		b.dlq = dlqWriter
	}
	return b
}

// WithMaxRetries 设置单条消息失败后的最大重试次数（<=0 表示仅尝试一次，不重试）。
func (b *ConsumerBuilder) WithMaxRetries(n int) *ConsumerBuilder {
	if n < 0 {
		n = 0
	}
	b.maxRetries = n
	return b
}

// WithAutoCommit 开启消息处理成功（或成功写入死信）后的自动提交 offset。
func (b *ConsumerBuilder) WithAutoCommit() *ConsumerBuilder {
	b.autoCommit = true
	return b
}

// Run 启动消费循环：提取链路追踪上下文后交由 handler 处理，失败按策略退避重试并可选转投死信；
// 当 ctx 取消时优雅退出。
func (b *ConsumerBuilder) Run(ctx context.Context, handler func(context.Context, kafka.Message) error) {
	if b == nil || handler == nil || b.reader == nil {
		return
	}

	backoff := b.minBackoff
	for {
		m, err := b.reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if b.log != nil {
				b.log.Error("kafka fetch failed", "err", err, "backoff", backoff)
			}
			if !sleepWithContext(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff, b.maxBackoff)
			continue
		}
		backoff = b.minBackoff

		msgCtx := ContextWithTrace(ctx, m)
		if !b.processMessage(ctx, msgCtx, m, handler) {
			return
		}
		if b.autoCommit {
			commitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := b.reader.CommitMessages(commitCtx, m); err != nil && b.log != nil {
				obs.LoggerWithTrace(msgCtx, b.log).Error("kafka commit offset failed",
					"topic", m.Topic, "partition", m.Partition, "offset", m.Offset, "err", err)
			}
			cancel()
		}
	}
}

func (b *ConsumerBuilder) processMessage(
	ctx, msgCtx context.Context,
	m kafka.Message,
	handler func(context.Context, kafka.Message) error,
) bool {
	var lastErr error
	retryBackoff := b.minBackoff
	for attempt := 0; attempt <= b.maxRetries; attempt++ {
		if attempt > 0 {
			if !sleepWithContext(ctx, retryBackoff) {
				return false
			}
			retryBackoff = nextBackoff(retryBackoff, b.maxBackoff)
		}
		lastErr = handler(msgCtx, m)
		if lastErr == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if b.log != nil {
			obs.LoggerWithTrace(msgCtx, b.log).Error("kafka handle message failed",
				"topic", m.Topic, "partition", m.Partition, "offset", m.Offset,
				"attempt", attempt+1, "max_attempts", b.maxRetries+1, "err", lastErr)
		}
	}
	if b.dlq == nil {
		return true
	}
	return b.deliverDLQ(ctx, msgCtx, m, lastErr.Error())
}

func (b *ConsumerBuilder) deliverDLQ(ctx, msgCtx context.Context, m kafka.Message, reason string) bool {
	dlqBackoff := b.minBackoff
	for {
		err := b.dlq.DeadLetterWithErr(msgCtx, m.Topic, m.Key, m.Value, reason)
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if b.log != nil {
			obs.LoggerWithTrace(msgCtx, b.log).Error("kafka dead letter failed, retrying",
				"topic", m.Topic, "partition", m.Partition, "offset", m.Offset,
				"backoff", dlqBackoff, "err", err)
		}
		if !sleepWithContext(ctx, dlqBackoff) {
			return false
		}
		dlqBackoff = nextBackoff(dlqBackoff, b.maxBackoff)
	}
}

func nextBackoff(current, max time.Duration) time.Duration {
	next := current * 2
	if next > max {
		return max
	}
	return next
}

func isNilReader(r MessageReader) bool {
	if r == nil {
		return true
	}
	if kr, ok := r.(*kafka.Reader); ok && kr == nil {
		return true
	}
	return false
}

func isNilDLQ(w DLQWriter) bool {
	if w == nil {
		return true
	}
	if kw, ok := w.(*Writer); ok && kw == nil {
		return true
	}
	return false
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

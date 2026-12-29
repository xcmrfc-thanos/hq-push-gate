// Package kafkax 封装 Kafka 生产/消费适配：protobuf 编解码、分区键与死信投递。
package kafkax

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/obs"
)

// Writer 线程安全的 Kafka 生产者。
type Writer struct {
	w   *kafka.Writer
	log *slog.Logger
}

// NewWriter 创建生产默认参数的 Kafka Writer（acks=all、Snappy 压缩与槽位感知分区器）。
func NewWriter(brokers []string, log *slog.Logger) *Writer {
	return &Writer{
		w: &kafka.Writer{
			Addr:         kafka.TCP(brokers...),
			Balancer:     NewSlotAwareBalancer(), // ws_push 按 key=slot 精确分区；其余按 key 哈希
			RequiredAcks: kafka.RequireAll,       // 生产口径：RF=3 + acks=all（dev 单副本 ISR=1 同样兼容）
			Compression:  kafka.Snappy,           // 降低 tick_raw/ws_push 网络与存储开销
			BatchSize:    256,
			BatchBytes:   1 << 20,
			BatchTimeout: 10 * time.Millisecond,
			Async:        false,
		},
		log: log,
	}
}

// PublishProto 以 protobuf 序列化写入，key 决定分区（如 tick 用 market:symbol，ws_push 用 gateway_slot）。
// context 中携带 trace_id 时自动写入 x-trace-id 消息头（见 docs/ops/observability/observability.md）。
func (k *Writer) PublishProto(ctx context.Context, topic, key string, msg proto.Message) error {
	val, err := proto.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal %T: %w", msg, err)
	}
	ctx, span := obs.StartSpan(ctx, "kafka.publish "+topic, trace.SpanKindProducer,
		attribute.String("messaging.system", "kafka"),
		attribute.String("messaging.destination.name", topic),
		attribute.String("messaging.kafka.key", key))
	defer span.End()
	err = k.w.WriteMessages(ctx, kafka.Message{Topic: topic, Key: []byte(key), Value: val, Headers: traceHeaders(ctx, nil)})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

// ProtoRecord 批量发布的一条 protobuf 消息：key 决定分区。
type ProtoRecord struct {
	Key string
	Msg proto.Message
}

// PublishProtoBatch 一次 WriteMessages 发布批量消息，避免逐条同步等待 broker ack。
// 所有消息共享调用方 context 中的 trace_id（HTTP 批量接入同属一条 trace）。
func (k *Writer) PublishProtoBatch(ctx context.Context, topic string, records []ProtoRecord) error {
	if len(records) == 0 {
		return nil
	}
	ctx, span := obs.StartSpan(ctx, "kafka.publish.batch "+topic, trace.SpanKindProducer,
		attribute.String("messaging.system", "kafka"),
		attribute.String("messaging.destination.name", topic),
		attribute.Int("messaging.batch.message_count", len(records)))
	defer span.End()
	baseHdrs := traceHeaders(ctx, nil)
	msgs := make([]kafka.Message, 0, len(records))
	for _, r := range records {
		val, err := proto.Marshal(r.Msg)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return fmt.Errorf("marshal %T: %w", r.Msg, err)
		}
		msgs = append(msgs, kafka.Message{
			Topic: topic, Key: []byte(r.Key), Value: val, Headers: baseHdrs,
		})
	}
	err := k.w.WriteMessages(ctx, msgs...)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

// PublishRaw 写入原始 payload（如死信封装）。
func (k *Writer) PublishRaw(ctx context.Context, topic, key string, value []byte, headers ...kafka.Header) error {
	ctx, span := obs.StartSpan(ctx, "kafka.publish.raw "+topic, trace.SpanKindProducer,
		attribute.String("messaging.system", "kafka"),
		attribute.String("messaging.destination.name", topic),
		attribute.String("messaging.kafka.key", key))
	defer span.End()
	err := k.w.WriteMessages(ctx, kafka.Message{Topic: topic, Key: []byte(key), Value: value, Headers: traceHeaders(ctx, headers)})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

// traceHeaders 将 context 中的 trace_id 追加为消息头（X-Trace-Id + W3C traceparent，已有不覆盖）。
// 当 context 未显式携带自研 trace_id 但存在有效 OTel SpanContext 时，从其兜底提取 trace_id 与 traceparent。
// 返回新切片，绝不复用或修改调用方传入的切片底层数组。
func traceHeaders(ctx context.Context, hdrs []kafka.Header) []kafka.Header {
	id := obs.TraceFromCtx(ctx)
	sc := trace.SpanContextFromContext(ctx)
	hasValidSC := sc.IsValid()
	if id == "" {
		if !hasValidSC {
			return hdrs
		}
		id = sc.TraceID().String()
	}
	hasX, hasTP := false, false
	for _, h := range hdrs {
		if strings.EqualFold(h.Key, obs.TraceHeader) {
			hasX = true
		}
		if strings.EqualFold(h.Key, obs.TraceparentHeader) {
			hasTP = true
		}
	}
	out := make([]kafka.Header, len(hdrs), len(hdrs)+2)
	copy(out, hdrs)
	if !hasX {
		out = append(out, kafka.Header{Key: obs.TraceHeader, Value: []byte(id)})
	}
	if !hasTP {
		tp := obs.TraceparentValue(id)
		if hasValidSC {
			tp = "00-" + sc.TraceID().String() + "-" + sc.SpanID().String() + "-" + sc.TraceFlags().String()
		}
		out = append(out, kafka.Header{Key: obs.TraceparentHeader, Value: []byte(tp)})
	}
	return out
}

type kafkaHeaderCarrier []kafka.Header

func (c kafkaHeaderCarrier) Get(key string) string {
	for _, h := range c {
		if strings.EqualFold(h.Key, key) {
			return string(h.Value)
		}
	}
	return ""
}

func (c kafkaHeaderCarrier) Set(_, _ string) {}

func (c kafkaHeaderCarrier) Keys() []string {
	out := make([]string, len(c))
	for i, h := range c {
		out[i] = h.Key
	}
	return out
}

// ContextWithTrace 从 Kafka 消息头提取 trace_id 与 W3C 上下文存入 context（消费侧入口用）。
// 单次遍历消息头并零 map 分配提取：兼容大小写不同的 x-trace-id（Go/Java/Flink）及 W3C traceparent（ADR-045）。
func ContextWithTrace(ctx context.Context, m kafka.Message) context.Context {
	if len(m.Headers) == 0 {
		return ctx
	}
	var xTraceID, tp string
	hasOTel := false
	for _, h := range m.Headers {
		if len(h.Value) == 0 {
			continue
		}
		switch {
		case xTraceID == "" && strings.EqualFold(h.Key, obs.TraceHeader):
			xTraceID = strings.TrimSpace(string(h.Value))
		case strings.EqualFold(h.Key, obs.TraceparentHeader):
			hasOTel = true
			if tp == "" {
				tp = strings.TrimSpace(string(h.Value))
			}
		case strings.EqualFold(h.Key, "tracestate") || strings.EqualFold(h.Key, "baggage"):
			hasOTel = true
		}
	}
	if hasOTel {
		ctx = otel.GetTextMapPropagator().Extract(ctx, kafkaHeaderCarrier(m.Headers))
	}
	if xTraceID != "" {
		return obs.WithTrace(ctx, xTraceID)
	}
	if tp != "" {
		if id := obs.TraceIDFromTraceparent(tp); id != "" {
			return obs.WithTrace(ctx, id)
		}
	}
	return ctx
}

// Close 关闭底层 Kafka Writer 并释放连接。
func (k *Writer) Close() error { return k.w.Close() }

// deadLetterHeaders 构造死信消息头：保留原始头并追加来源、原因与截止时间。
func deadLetterHeaders(sourceTopic, reason string, orig []kafka.Header, now time.Time) []kafka.Header {
	return append(orig[:len(orig):len(orig)],
		kafka.Header{Key: "x-source-topic", Value: []byte(sourceTopic)},
		kafka.Header{Key: "x-reason", Value: []byte(reason)},
		kafka.Header{Key: "x-deadline", Value: []byte(now.UTC().Format(time.RFC3339))},
	)
}

// DeadLetterWithErr 将失败消息转投死信 Topic 并把投递失败真实返回给调用方，
// 供消费侧在 DLQ 不可用时拒绝提交 offset（避免消息静默丢失）。
func (k *Writer) DeadLetterWithErr(ctx context.Context, srcTopic string, key, payload []byte, reason string) error {
	hdrs := deadLetterHeaders(srcTopic, reason, nil, time.Now())
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := k.PublishRaw(ctx, contract.TopicDeadLetter, string(key), payload, hdrs...)
	if err != nil && k.log != nil {
		k.log.Error("publish dead letter failed", "source", srcTopic, "err", err)
	}
	return err
}

const (
	consumerBackoffInitial = 200 * time.Millisecond
	consumerBackoffMax     = 5 * time.Second
)

// RunConsumer 运行带指数退避（200ms 起翻倍，封顶 5s）的 Kafka 消费循环：
// 收到消息后提取链路追踪上下文再交由 handler 处理，offset 提交策略由 handler 自行控制；
// 当 ctx 取消时优雅退出。
func RunConsumer(ctx context.Context, reader *kafka.Reader, log *slog.Logger, handler func(context.Context, kafka.Message) error) {
	if reader == nil || handler == nil {
		return
	}
	runConsumerLoop(ctx, reader.FetchMessage, log, consumerBackoffInitial, consumerBackoffMax, handler)
}

func runConsumerLoop(
	ctx context.Context,
	fetch func(context.Context) (kafka.Message, error),
	log *slog.Logger,
	initBackoff, maxBackoff time.Duration,
	handler func(context.Context, kafka.Message) error,
) {
	backoff := initBackoff
	for {
		m, err := fetch(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if log != nil {
				log.Error("kafka fetch failed", "err", err, "backoff", backoff)
			}
			if !sleepWithContext(ctx, backoff) {
				return
			}
			if backoff < maxBackoff {
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
			}
			continue
		}
		backoff = initBackoff
		msgCtx := ContextWithTrace(ctx, m)
		if err := handler(msgCtx, m); err != nil {
			if ctx.Err() != nil {
				return
			}
			if log != nil {
				obs.LoggerWithTrace(msgCtx, log).Error("kafka handle message failed",
					"topic", m.Topic, "partition", m.Partition, "offset", m.Offset, "err", err)
			}
		}
	}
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

// ReaderConfig 消费者配置。组内消费使用 GroupID；ws_push 分区手动消费使用 Slot。
type ReaderConfig struct {
	Brokers []string
	Group   string // 消费组（组消费模式必填）
	Topic   string
	Slot    int // >=0 表示手动消费 ws_push 的该分区（槽位）
	// StartFromLatest 首次建组/无已提交 offset 时从最新开始，避免回放保留期内历史；
	// 已有组提交 offset 时仍以已提交 offset 为准（由 kafka-go 处理）。
	StartFromLatest bool
}

// NewReader 创建组消费 Reader（自动分区均衡、组内提交）。
func NewReader(cfg ReaderConfig) *kafka.Reader {
	start := kafka.FirstOffset
	if cfg.StartFromLatest {
		start = kafka.LastOffset
	}
	return kafka.NewReader(kafka.ReaderConfig{
		Brokers:     cfg.Brokers,
		GroupID:     cfg.Group,
		GroupTopics: []string{cfg.Topic},
		MinBytes:    1,
		MaxBytes:    10e6,
		StartOffset: start,
	})
}

// NewSlotReader 创建 ws_push 单分区手动消费 Reader（槽位租约持有者专用）。
// offset 管理由调用方负责（Redis 提交），保证实例重启后从上次进度继续。
func NewSlotReader(cfg ReaderConfig, startOffset int64) (*kafka.Reader, error) {
	r := kafka.NewReader(kafka.ReaderConfig{
		Brokers:   cfg.Brokers,
		Topic:     cfg.Topic,
		Partition: cfg.Slot,
		MinBytes:  1,
		MaxBytes:  10e6,
	})
	if err := r.SetOffset(startOffset); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

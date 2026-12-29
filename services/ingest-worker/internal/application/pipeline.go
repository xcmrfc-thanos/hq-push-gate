package application

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/ingest-worker/internal/domain"
)

// Sink 定义批量落库策略接口（ClickHouse / Doris 等基础设施适配器实现）。
type Sink[T any] interface {
	Name() string
	Write(ctx context.Context, rows []T) error
}

// DecodeFunc 将 Kafka 原始载荷解码为领域行与可选的 protobuf trace_id。
type DecodeFunc[T any] func(raw []byte) (row T, protoTraceID string, err error)

// IngestMetrics 聚合 ingest-worker 的消费、写入与错误 Prometheus 指标。
type IngestMetrics struct {
	TicksIn      *prometheus.CounterVec
	TicksWritten *prometheus.CounterVec
	KlineIn      *prometheus.CounterVec
	KlineWritten *prometheus.CounterVec
	AlertIn      *prometheus.CounterVec
	AlertWritten *prometheus.CounterVec
	WriteErrs    *prometheus.CounterVec
}

// NewIngestMetrics 在服务级注册表上注册全部 ingest-worker 指标。
func NewIngestMetrics(m *obs.Metrics) *IngestMetrics {
	return &IngestMetrics{
		TicksIn:      m.Counter("ingest_ticks_consumed_total", "消费 tick 数"),
		TicksWritten: m.Counter("ingest_ticks_written_total", "写入 ClickHouse 行数"),
		KlineIn:      m.Counter("ingest_kline_consumed_total", "消费 snapshot_kline 数"),
		KlineWritten: m.Counter("ingest_kline_written_total", "写入 ClickHouse kline 行数"),
		AlertIn:      m.Counter("ingest_alert_events_consumed_total", "消费 alert_event 数"),
		AlertWritten: m.Counter("ingest_alert_events_written_total", "写入 Doris alert_event 行数"),
		WriteErrs:    m.Counter("ingest_write_errors_total", "写入失败次数"),
	}
}

// MessageConsumer 抽象 Kafka 消息拉取与位移提交端口（生产由 *kafka.Reader 实现，单测可注入内存替身）。
type MessageConsumer interface {
	FetchMessage(ctx context.Context) (kafka.Message, error)
	CommitMessages(ctx context.Context, msgs ...kafka.Message) error
	Close() error
}

// BatchPipelineConfig 定义通用批处理消费流水线的装配参数。
type BatchPipelineConfig[T any] struct {
	Brokers        []string
	GroupID        string
	Topic          string
	BatchSize      int
	FlushInterval  time.Duration
	Decode         DecodeFunc[T]
	Sink           Sink[T]
	DLQ            kafkax.DLQWriter
	Consumed       *prometheus.CounterVec
	Written        *prometheus.CounterVec
	WriteErrs      *prometheus.CounterVec
	Log            *slog.Logger
	Consumer       MessageConsumer // 可选注入消费者；为空时自动创建 kafka.Reader
	BackoffInitial time.Duration   // 可选退避基值（默认 200ms，作用于刷写/拉取/DLQ 重试）
	BackoffMax     time.Duration   // 可选退避上限（默认 5s）
}

// BatchPipeline 泛型批处理消费流水线：通过 kafkax.ConsumerBuilder 拉取并解包消息、
// 按批写入 Sink，并在遇到毒丸消息时先冲刷有效缓冲再以指数退避投递 DLQ 与提交位移。
type BatchPipeline[T any] struct {
	cfg BatchPipelineConfig[T]
}

// NewBatchPipeline 创建泛型批处理消费流水线。
func NewBatchPipeline[T any](cfg BatchPipelineConfig[T]) *BatchPipeline[T] {
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = time.Second
	}
	return &BatchPipeline[T]{cfg: cfg}
}

// StartPipeline 在 WaitGroup 管理下异步启动批处理消费流水线。
func StartPipeline[T any](wg *sync.WaitGroup, ctx context.Context, cfg BatchPipelineConfig[T]) {
	p := NewBatchPipeline(cfg)
	wg.Add(1)
	go func() {
		defer wg.Done()
		p.Run(ctx)
	}()
}

// Run 启动定时刷写协程与 Kafka 消费循环；ctx 取消后等待定时协程退出并执行有界最终冲刷。
func (p *BatchPipeline[T]) Run(ctx context.Context) {
	var (
		reader   *kafka.Reader
		consumer MessageConsumer
	)
	if p.cfg.Consumer != nil {
		consumer = p.cfg.Consumer
	} else {
		reader = kafkax.NewReader(kafkax.ReaderConfig{
			Brokers: p.cfg.Brokers, Group: p.cfg.GroupID, Topic: p.cfg.Topic,
		})
		consumer = reader
	}
	defer func() { _ = consumer.Close() }()

	commit := commitMessages(consumer, p.cfg.Log)
	batcher := p.newBatcher()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(p.cfg.FlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				batcher.Flush(ctx, commit)
			}
		}
	}()

	var poisonMsg kafka.Message
	var dlqWriter kafkax.DLQWriter
	if p.cfg.DLQ != nil {
		dlqWriter = &poisonCommitDLQ{
			inner:   p.cfg.DLQ,
			commit:  commit,
			current: func() kafka.Message { return poisonMsg },
		}
	}
	if reader != nil {
		builder := kafkax.NewConsumerBuilder(reader, p.cfg.Log)
		if p.cfg.BackoffInitial > 0 || p.cfg.BackoffMax > 0 {
			builder.WithBackoff(p.cfg.BackoffInitial, p.cfg.BackoffMax)
		}
		if dlqWriter != nil {
			builder.WithDLQ(dlqWriter)
		}
		builder.Run(ctx, func(msgCtx context.Context, m kafka.Message) error {
			return p.handleMessage(msgCtx, m, batcher, commit, &poisonMsg)
		})
	} else {
		p.consumeInjected(ctx, consumer, batcher, commit, dlqWriter, &poisonMsg)
	}

	wg.Wait()
	finalCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	batcher.Flush(finalCtx, commit)
	cancel()
}

func (p *BatchPipeline[T]) consumeInjected(
	ctx context.Context,
	consumer MessageConsumer,
	batcher *Batcher[T],
	commit func([]kafka.Message),
	dlqWriter kafkax.DLQWriter,
	poisonMsg *kafka.Message,
) {
	base, maxB := p.backoffBounds()
	fetchBackoff := base
	for {
		m, err := consumer.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if !sleepBackoff(ctx, fetchBackoff) {
				return
			}
			fetchBackoff = min(fetchBackoff*2, maxB)
			continue
		}
		fetchBackoff = base

		msgCtx := kafkax.ContextWithTrace(ctx, m)
		herr := p.handleMessage(msgCtx, m, batcher, commit, poisonMsg)
		if herr == nil {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if dlqWriter == nil {
			continue
		}
		dlqBackoff := base
		for {
			if derr := dlqWriter.DeadLetterWithErr(msgCtx, m.Topic, m.Key, m.Value, herr.Error()); derr == nil {
				break
			}
			if ctx.Err() != nil || !sleepBackoff(ctx, dlqBackoff) {
				return
			}
			dlqBackoff = min(dlqBackoff*2, maxB)
		}
	}
}

func (p *BatchPipeline[T]) backoffBounds() (time.Duration, time.Duration) {
	base := p.cfg.BackoffInitial
	if base <= 0 {
		base = 200 * time.Millisecond
	}
	maxB := p.cfg.BackoffMax
	if maxB <= 0 {
		maxB = 5 * time.Second
	}
	if maxB < base {
		maxB = base
	}
	return base, maxB
}

func sleepBackoff(ctx context.Context, d time.Duration) bool {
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

func (p *BatchPipeline[T]) newBatcher() *Batcher[T] {
	b := NewBatcher[T](p.cfg.BatchSize, p.cfg.Sink.Name(), p.cfg.Log,
		func(wctx context.Context, rows []T) error {
			if err := p.cfg.Sink.Write(wctx, rows); err != nil {
				return err
			}
			if p.cfg.Written != nil {
				p.cfg.Written.WithLabelValues().Add(float64(len(rows)))
			}
			return nil
		},
		func() {
			if p.cfg.WriteErrs != nil {
				p.cfg.WriteErrs.WithLabelValues().Inc()
			}
		},
	)
	if p.cfg.BackoffInitial > 0 || p.cfg.BackoffMax > 0 {
		b.retryBase, b.retryMax = p.backoffBounds()
	}
	return b
}

func (p *BatchPipeline[T]) handleMessage(
	msgCtx context.Context,
	m kafka.Message,
	batcher *Batcher[T],
	commit func([]kafka.Message),
	poisonOut *kafka.Message,
) error {
	row, protoTraceID, err := p.cfg.Decode(m.Value)
	if err != nil {
		if p.cfg.Log != nil {
			obs.LoggerWithTrace(msgCtx, p.cfg.Log).Error("bad kafka payload", "topic", p.cfg.Topic, "err", err)
		}
		if !batcher.FlushWithRetry(msgCtx, commit) {
			return msgCtx.Err()
		}
		if poisonOut != nil {
			*poisonOut = m
		}
		return err
	}
	if obs.TraceFromCtx(msgCtx) == "" && protoTraceID != "" {
		msgCtx = obs.WithTrace(msgCtx, protoTraceID)
	}
	full := batcher.Add(row, m, obs.TraceFromCtx(msgCtx))
	if p.cfg.Consumed != nil {
		p.cfg.Consumed.WithLabelValues().Inc()
	}
	if full {
		if !batcher.FlushWithRetry(msgCtx, commit) {
			return msgCtx.Err()
		}
	}
	return nil
}

// poisonCommitDLQ 包装 DLQWriter：仅当死信投递成功后提交对应毒丸消息 offset。
// 投递失败时返回错误交由 kafkax.ConsumerBuilder 按指数退避持续重试，绝不静默退出消费循环。
type poisonCommitDLQ struct {
	inner   kafkax.DLQWriter
	commit  func([]kafka.Message)
	current func() kafka.Message
}

func (d *poisonCommitDLQ) DeadLetterWithErr(ctx context.Context, srcTopic string, key, payload []byte, reason string) error {
	if err := d.inner.DeadLetterWithErr(ctx, srcTopic, key, payload, reason); err != nil {
		return err
	}
	if d.commit != nil && d.current != nil {
		d.commit([]kafka.Message{d.current()})
	}
	return nil
}

// DecodeTick 将 protobuf Tick 解码为领域 TickRow。
func DecodeTick(raw []byte) (domain.TickRow, string, error) {
	var t hqv1.Tick
	if err := proto.Unmarshal(raw, &t); err != nil {
		return domain.TickRow{}, "", err
	}
	return domain.TickRow{
		Market: t.Market.String(), Symbol: t.Symbol, TSMS: t.TimestampMs,
		LastPrice: t.LastPrice, Open: t.Open, High: t.High, Low: t.Low,
		PreClose: t.PreClose, Volume: t.Volume, Amount: t.Amount,
	}, t.GetTraceId(), nil
}

// DecodeKline 将 protobuf Kline 解码为领域 KlineRow。
func DecodeKline(raw []byte) (domain.KlineRow, string, error) {
	var k hqv1.Kline
	if err := proto.Unmarshal(raw, &k); err != nil {
		return domain.KlineRow{}, "", err
	}
	return domain.KlineRow{
		Market: k.Market.String(), Symbol: k.Symbol, PeriodMin: uint16(k.PeriodMin),
		BeginTS: k.BeginTsMs, Open: k.Open, High: k.High, Low: k.Low, Close: k.Close,
		Volume: k.Volume, Amount: k.Amount,
	}, k.GetTraceId(), nil
}

// DecodeAlertEvent 将 protobuf AlertEvent 解码为领域 AlertEventRow。
func DecodeAlertEvent(raw []byte) (domain.AlertEventRow, string, error) {
	var evt hqv1.AlertEvent
	if err := proto.Unmarshal(raw, &evt); err != nil {
		return domain.AlertEventRow{}, "", err
	}
	return domain.AlertEventRow{
		EventID: evt.EventId, RuleID: evt.RuleId, Version: evt.Version,
		Market: evt.Market.String(), Symbol: evt.Symbol, Title: evt.Title,
		DetailJSON: evt.DetailJson, TriggerTS: evt.TriggerTs,
	}, evt.GetTraceId(), nil
}

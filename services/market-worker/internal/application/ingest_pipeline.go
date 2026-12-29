package application

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/market-worker/internal/domain"
)

// Sink 定义批量落库策略接口（由 ClickHouse 基础设施适配器实现）。
type Sink[T any] interface {
	Name() string
	Write(ctx context.Context, rows []T) error
}

// DecodeFunc 将 Kafka 原始载荷解码为领域行与可选的 protobuf trace_id。
type DecodeFunc[T any] func(raw []byte) (row T, protoTraceID string, err error)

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
	builder := kafkax.NewConsumerBuilder(reader, p.cfg.Log).WithMessageReader(consumer)
	if p.cfg.BackoffInitial > 0 || p.cfg.BackoffMax > 0 {
		builder.WithBackoff(p.cfg.BackoffInitial, p.cfg.BackoffMax)
	}
	if dlqWriter != nil {
		builder.WithDLQ(dlqWriter)
	}
	builder.Run(ctx, func(msgCtx context.Context, m kafka.Message) error {
		return p.handleMessage(msgCtx, m, batcher, commit, &poisonMsg)
	})

	wg.Wait()
	finalCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	batcher.Flush(finalCtx, commit)
	cancel()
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

type alertDetailMeta struct {
	UserID       string   `json:"user_id"`
	TriggerPrice *float64 `json:"trigger_price"`
	Price        *float64 `json:"price"`
	LastPrice    *float64 `json:"last_price"`
	LastPriceCam *float64 `json:"lastPrice"`
	Channels     string   `json:"channels"`
	Status       string   `json:"status"`
}

// DecodeAlertEvent 将 protobuf AlertEvent 解码为 ClickHouse alert_event_detail 归档行。
func DecodeAlertEvent(raw []byte) (domain.AlertEventRow, string, error) {
	var evt hqv1.AlertEvent
	if err := proto.Unmarshal(raw, &evt); err != nil {
		return domain.AlertEventRow{}, "", err
	}
	row := domain.AlertEventRow{
		EventID:   evt.EventId,
		RuleID:    evt.RuleId,
		Market:    evt.Market.String(),
		Symbol:    evt.Symbol,
		TriggerTS: evt.TriggerTs,
		Status:    "TRIGGERED",
	}
	if evt.DetailJson != "" {
		var meta alertDetailMeta
		if err := json.Unmarshal([]byte(evt.DetailJson), &meta); err == nil {
			row.UserID = meta.UserID
			row.Channels = meta.Channels
			if meta.Status != "" {
				row.Status = meta.Status
			}
			switch {
			case meta.TriggerPrice != nil:
				row.TriggerPrice = *meta.TriggerPrice
			case meta.Price != nil:
				row.TriggerPrice = *meta.Price
			case meta.LastPrice != nil:
				row.TriggerPrice = *meta.LastPrice
			case meta.LastPriceCam != nil:
				row.TriggerPrice = *meta.LastPriceCam
			}
		}
	}
	return row, evt.GetTraceId(), nil
}

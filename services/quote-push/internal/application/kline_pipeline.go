package application

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/quote-push/internal/domain"
)

// KlineCurStore 定义最新闭合 K 线缓存写入端口（供订阅即回补使用）。
type KlineCurStore interface {
	WriteKlineCur(ctx context.Context, market, symbol string, periodMin int, raw []byte) error
}

// KlinePipeline 编排 snapshot_kline 消费：更新 Redis 当前 bar 并按槽位扇出到 ws_push。
type KlinePipeline struct {
	brokers   []string
	groupID   string
	router    *Router
	store     KlineCurStore
	writer    ProtoPublisher
	kafkaExec *resilience.Executor
	metrics   *PushMetrics
	log       *slog.Logger
}

// NewKlinePipeline 创建闭合 K 线扇出流水线。
func NewKlinePipeline(
	brokers []string,
	groupID string,
	router *Router,
	store KlineCurStore,
	writer ProtoPublisher,
	kafkaExec *resilience.Executor,
	metrics *PushMetrics,
	log *slog.Logger,
) *KlinePipeline {
	return &KlinePipeline{
		brokers:   brokers,
		groupID:   groupID,
		router:    router,
		store:     store,
		writer:    writer,
		kafkaExec: kafkaExec,
		metrics:   metrics,
		log:       log,
	}
}

// Run 启动 snapshot_kline 消费循环，借助共享 ConsumerBuilder 自动退避并在处理成功后提交 offset。
func (p *KlinePipeline) Run(ctx context.Context) {
	reader := kafkax.NewReader(kafkax.ReaderConfig{
		Brokers: p.brokers, Group: p.groupID + "-kline", Topic: contract.TopicSnapshotKline,
		StartFromLatest: true,
	})
	defer func() { _ = reader.Close() }()

	kafkax.NewConsumerBuilder(reader, p.log).
		WithBackoff(100*time.Millisecond, 2*time.Second).
		WithAutoCommit().
		Run(ctx, p.HandleMessage)
}

// HandleMessage 处理单条闭合 K 线消息：写当前 bar 缓存、解析订阅路由并重试扇出至 ws_push。
func (p *KlinePipeline) HandleMessage(msgCtx context.Context, m kafka.Message) error {
	var k hqv1.Kline
	if err := proto.Unmarshal(m.Value, &k); err != nil {
		if p.log != nil {
			p.log.Error("bad kline payload", "err", err)
		}
		return nil
	}
	if p.metrics != nil && p.metrics.KlineConsumed != nil {
		p.metrics.KlineConsumed.WithLabelValues().Inc()
	}
	symKey := domain.SymbolKey(k.Market, k.Symbol)
	if p.store != nil {
		if err := p.store.WriteKlineCur(msgCtx, k.Market.String(), k.Symbol, int(k.PeriodMin), m.Value); err != nil {
			if p.metrics != nil && p.metrics.KlineCurErrs != nil {
				p.metrics.KlineCurErrs.WithLabelValues().Inc()
			}
			if p.log != nil {
				obs.LoggerWithTrace(msgCtx, p.log).Error("write kline cur failed",
					"market", k.Market.String(), "symbol", k.Symbol, "period", k.PeriodMin, "err", err)
			}
		}
	}

	var targets map[string][]Target
	for {
		var err error
		targets, err = p.router.Resolve(msgCtx, []string{symKey})
		if err == nil {
			break
		}
		if msgCtx.Err() != nil {
			return msgCtx.Err()
		}
		if p.metrics != nil && p.metrics.RouteErrs != nil {
			p.metrics.RouteErrs.WithLabelValues().Inc()
		}
		if p.log != nil {
			p.log.Error("resolve kline route failed, retrying", "err", err)
		}
		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-msgCtx.Done():
			timer.Stop()
			return msgCtx.Err()
		case <-timer.C:
		}
	}

	traceID := k.GetTraceId()
	if traceID == "" {
		traceID = obs.TraceFromCtx(msgCtx)
	}
	for _, tgt := range targets[symKey] {
		key := strconv.FormatUint(uint64(tgt.GatewaySlot), 10)
		wsMsg := &hqv1.WsPushMsg{
			GatewayId:   tgt.GatewayID,
			GatewaySlot: tgt.GatewaySlot,
			TraceId:     traceID,
			Payload:     &hqv1.WsPushMsg_Kline{Kline: &k},
		}
		if err := publishWithRetry(msgCtx, p.writer, p.kafkaExec, contract.TopicWsPush, key, wsMsg, p.log); err != nil {
			return err
		}
		if p.metrics != nil && p.metrics.Published != nil {
			p.metrics.Published.WithLabelValues(key).Inc()
		}
		if p.metrics != nil && p.metrics.KlinePublished != nil {
			p.metrics.KlinePublished.WithLabelValues(key).Inc()
		}
	}
	return nil
}

func publishWithRetry(
	ctx context.Context,
	w ProtoPublisher,
	exec *resilience.Executor,
	topic, key string,
	msg proto.Message,
	log *slog.Logger,
) error {
	backoff := 200 * time.Millisecond
	for {
		err := exec.Do(ctx, func(cctx context.Context) error {
			return w.PublishProto(cctx, topic, key, msg)
		})
		if err == nil {
			return nil
		}
		if log != nil {
			obs.LoggerWithTrace(ctx, log).Error("publish ws_push failed, retrying",
				"topic", topic, "key", key, "err", err, "backoff", backoff)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff = min(backoff*2, 5*time.Second)
	}
}

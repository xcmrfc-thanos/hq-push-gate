package application

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/market-worker/internal/domain"
)

const (
	defaultKlineBatchWindow    = 50 * time.Millisecond
	defaultKlineBatchMax       = 256
	defaultKlineCommitInterval = time.Second
)

// KlineCurStore 定义最新闭合 K 线缓存写入端口（供订阅即回补使用）。
type KlineCurStore interface {
	WriteKlineCur(ctx context.Context, market, symbol string, periodMin int, raw []byte) error
}

// BatchKlineCurStore 可选批量写入当前闭合 K 线缓存端口（单次 Redis Pipeline）。
type BatchKlineCurStore interface {
	WriteKlineCurBatch(ctx context.Context, items []domain.KlineCur) error
}

type klineBuffered struct {
	kline   *hqv1.Kline
	raw     []byte
	symKey  string
	traceID string
	msg     kafka.Message
}

// KlinePipeline 编排 snapshot_kline 消费：微批缓冲（50ms 或 256 条）、Pipeline 写当前 bar、
// 单次 PublishProtoBatch 扇出到 ws_push，并按分区周期提交最高 offset。
type KlinePipeline struct {
	brokers        []string
	groupID        string
	batchWindow    time.Duration
	batchMax       int
	commitInterval time.Duration
	router         *Router
	store          KlineCurStore
	writer         ProtoPublisher
	kafkaExec      *resilience.Executor
	metrics        *PushMetrics
	log            *slog.Logger

	mu      sync.Mutex
	buf     []klineBuffered
	pending OffsetPending
}

// NewKlinePipeline 创建闭合 K 线微批扇出流水线。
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
		brokers:        brokers,
		groupID:        groupID,
		batchWindow:    defaultKlineBatchWindow,
		batchMax:       defaultKlineBatchMax,
		commitInterval: defaultKlineCommitInterval,
		router:         router,
		store:          store,
		writer:         writer,
		kafkaExec:      kafkaExec,
		metrics:        metrics,
		log:            log,
	}
}

// Run 启动 snapshot_kline 消费循环、微批定时刷写协程与周期 offset 提交协程；
// ctx 取消后等待内部协程退出，执行最终冲刷并提交残留位移。
func (p *KlinePipeline) Run(ctx context.Context) {
	reader := kafkax.NewReader(kafkax.ReaderConfig{
		Brokers: p.brokers, Group: p.groupID + "-kline", Topic: contract.TopicSnapshotKline,
		StartFromLatest: true,
	})
	defer func() { _ = reader.Close() }()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(p.batchWindow)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				p.Flush(ctx)
			}
		}
	}()
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(p.commitInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if msgs := p.pending.Take(); len(msgs) > 0 {
					commitWithTimeout(reader, msgs, p.log)
				}
			}
		}
	}()

	kafkax.NewConsumerBuilder(reader, p.log).
		WithBackoff(100*time.Millisecond, 2*time.Second).
		Run(ctx, p.HandleMessage)

	wg.Wait()
	finalCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	p.Flush(finalCtx)
	cancel()
	if msgs := p.pending.Take(); len(msgs) > 0 {
		commitWithTimeout(reader, msgs, p.log)
	}
}

// HandleMessage 解码单条闭合 K 线消息并加入微批缓冲，达到批量上限时立即触发 Flush。
func (p *KlinePipeline) HandleMessage(msgCtx context.Context, m kafka.Message) error {
	var k hqv1.Kline
	if err := proto.Unmarshal(m.Value, &k); err != nil {
		if p.log != nil {
			p.log.Error("bad kline payload", "err", err)
		}
		p.pending.Mark(m)
		return nil
	}
	if p.metrics != nil && p.metrics.KlineConsumed != nil {
		p.metrics.KlineConsumed.WithLabelValues().Inc()
	}
	traceID := k.GetTraceId()
	if traceID == "" {
		traceID = obs.TraceFromCtx(msgCtx)
	}
	item := klineBuffered{
		kline:   &k,
		raw:     m.Value,
		symKey:  domain.SymbolKey(k.Market, k.Symbol),
		traceID: traceID,
		msg:     m,
	}
	p.mu.Lock()
	p.buf = append(p.buf, item)
	shouldFlush := len(p.buf) >= p.batchMax
	p.mu.Unlock()

	if shouldFlush {
		p.Flush(msgCtx)
	}
	return nil
}

// Flush 刷出微批缓冲：Pipeline 写入当前闭合 K 线缓存、批量解析路由并单次 PublishProtoBatch 扇出至 ws_push。
func (p *KlinePipeline) Flush(ctx context.Context) {
	items := p.takeBuffered()
	if len(items) == 0 {
		return
	}

	p.writeKlineCurs(ctx, items)

	symKeys := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		if _, ok := seen[it.symKey]; !ok {
			seen[it.symKey] = struct{}{}
			symKeys = append(symKeys, it.symKey)
		}
	}

	targetsBySym, err := p.router.Resolve(ctx, symKeys)
	if err != nil {
		if p.metrics != nil && p.metrics.RouteErrs != nil {
			p.metrics.RouteErrs.WithLabelValues().Inc()
		}
		if len(targetsBySym) == 0 {
			if p.log != nil {
				p.log.Error("resolve kline route failed", "err", err)
			}
			return
		}
		if p.log != nil {
			p.log.Warn("resolve kline route partially failed, publishing available targets", "err", err)
		}
	}

	records := make([]kafkax.ProtoRecord, 0, len(items))
	keys := make([]string, 0, len(items))
	batchCtx := ctx
	for _, it := range items {
		if it.traceID != "" && obs.TraceFromCtx(batchCtx) == "" {
			batchCtx = obs.WithTrace(batchCtx, it.traceID)
		}
		for _, tgt := range targetsBySym[it.symKey] {
			key := strconv.FormatUint(uint64(tgt.GatewaySlot), 10)
			wsMsg := &hqv1.WsPushMsg{
				GatewayId:   tgt.GatewayID,
				GatewaySlot: tgt.GatewaySlot,
				TraceId:     it.traceID,
				Payload:     &hqv1.WsPushMsg_Kline{Kline: it.kline},
			}
			records = append(records, kafkax.ProtoRecord{Key: key, Msg: wsMsg})
			keys = append(keys, key)
		}
	}
	if len(records) > 0 {
		if err := publishBatchWithRetry(batchCtx, p.writer, p.kafkaExec, contract.TopicWsPush, records, p.log); err != nil {
			if p.log != nil {
				obs.LoggerWithTrace(batchCtx, p.log).Error("publish kline ws_push batch failed", "count", len(records), "err", err)
			}
			return
		}
		if p.metrics != nil {
			for _, key := range keys {
				if p.metrics.Published != nil {
					p.metrics.Published.WithLabelValues(key).Inc()
				}
				if p.metrics.KlinePublished != nil {
					p.metrics.KlinePublished.WithLabelValues(key).Inc()
				}
			}
		}
	}
	for _, it := range items {
		p.pending.Mark(it.msg)
	}
}

func (p *KlinePipeline) takeBuffered() []klineBuffered {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.buf) == 0 {
		return nil
	}
	items := p.buf
	p.buf = nil
	return items
}

func (p *KlinePipeline) writeKlineCurs(ctx context.Context, items []klineBuffered) {
	if p.store == nil {
		return
	}
	if bs, ok := p.store.(BatchKlineCurStore); ok {
		curs := make([]domain.KlineCur, len(items))
		for i, it := range items {
			curs[i] = domain.KlineCur{
				Market:    it.kline.Market.String(),
				Symbol:    it.kline.Symbol,
				PeriodMin: int(it.kline.PeriodMin),
				Raw:       it.raw,
			}
		}
		if err := bs.WriteKlineCurBatch(ctx, curs); err != nil {
			if p.metrics != nil && p.metrics.KlineCurErrs != nil {
				p.metrics.KlineCurErrs.WithLabelValues().Inc()
			}
			if p.log != nil {
				obs.LoggerWithTrace(ctx, p.log).Error("write kline cur batch failed", "count", len(curs), "err", err)
			}
		}
		return
	}
	for _, it := range items {
		if err := p.store.WriteKlineCur(ctx, it.kline.Market.String(), it.kline.Symbol, int(it.kline.PeriodMin), it.raw); err != nil {
			if p.metrics != nil && p.metrics.KlineCurErrs != nil {
				p.metrics.KlineCurErrs.WithLabelValues().Inc()
			}
			if p.log != nil {
				obs.LoggerWithTrace(ctx, p.log).Error("write kline cur failed",
					"market", it.kline.Market.String(), "symbol", it.kline.Symbol, "period", it.kline.PeriodMin, "err", err)
			}
		}
	}
}

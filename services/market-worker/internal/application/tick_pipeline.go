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

// ProtoPublisher 定义 Kafka protobuf 消息发布端口（*kafkax.Writer 天然实现）。
type ProtoPublisher interface {
	PublishProto(ctx context.Context, topic, key string, msg proto.Message) error
	PublishProtoBatch(ctx context.Context, topic string, records []kafkax.ProtoRecord) error
}

// SnapshotStore 定义行情热快照持久化端口（由 internal/infrastructure.RedisStore 实现）。
type SnapshotStore interface {
	WriteSnapshots(ctx context.Context, ticks []*hqv1.Tick) error
}

// OffsetPending 按分区维护最高已消费 offset，用于批量周期提交。
type OffsetPending struct {
	mu     sync.Mutex
	byPart map[int]*kafka.Message
}

// Mark 记录分区的最新消费位移（仅保留该分区更大的 offset）。
func (p *OffsetPending) Mark(m kafka.Message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byPart == nil {
		p.byPart = make(map[int]*kafka.Message)
	}
	if cur := p.byPart[m.Partition]; cur == nil || m.Offset > cur.Offset {
		cp := m
		p.byPart[m.Partition] = &cp
	}
}

// Take 取出当前待提交的各分区最高 offset 并清空缓存。
func (p *OffsetPending) Take() []kafka.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.byPart) == 0 {
		return nil
	}
	out := make([]kafka.Message, 0, len(p.byPart))
	for _, m := range p.byPart {
		out = append(out, *m)
	}
	clear(p.byPart)
	return out
}

// TickPipeline 编排 tick_raw 消费、窗口合并、快照写库、槽位扇出与批量 offset 提交。
type TickPipeline struct {
	brokers        []string
	groupID        string
	mergeWindow    time.Duration
	commitInterval time.Duration
	merger         *Merger
	router         *Router
	store          SnapshotStore
	writer         ProtoPublisher
	kafkaExec      *resilience.Executor
	metrics        *PushMetrics
	log            *slog.Logger
	pending        OffsetPending
}

// NewTickPipeline 创建实时行情合并扇出流水线。
func NewTickPipeline(
	brokers []string,
	groupID string,
	mergeWindow, commitInterval time.Duration,
	merger *Merger,
	router *Router,
	store SnapshotStore,
	writer ProtoPublisher,
	kafkaExec *resilience.Executor,
	metrics *PushMetrics,
	log *slog.Logger,
) *TickPipeline {
	if mergeWindow <= 0 {
		mergeWindow = 200 * time.Millisecond
	}
	if commitInterval <= 0 {
		commitInterval = time.Second
	}
	return &TickPipeline{
		brokers:        brokers,
		groupID:        groupID,
		mergeWindow:    mergeWindow,
		commitInterval: commitInterval,
		merger:         merger,
		router:         router,
		store:          store,
		writer:         writer,
		kafkaExec:      kafkaExec,
		metrics:        metrics,
		log:            log,
	}
}

// Run 启动 tick_raw 消费循环、合并窗口刷写协程与周期 offset 提交协程；
// ctx 取消后等待内部协程退出，执行最终窗口冲刷并提交残留位移。
func (p *TickPipeline) Run(ctx context.Context) {
	reader := kafkax.NewReader(kafkax.ReaderConfig{
		Brokers: p.brokers, Group: p.groupID, Topic: contract.TopicTickRaw,
		StartFromLatest: true,
	})
	defer func() { _ = reader.Close() }()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(p.mergeWindow)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				p.setQueueDepth(p.merger.Len())
				p.Flush(ctx)
				p.setQueueDepth(p.merger.Len())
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

// HandleMessage 解码单条 tick_raw 消息并写入合并窗口。
func (p *TickPipeline) HandleMessage(msgCtx context.Context, m kafka.Message) error {
	var t hqv1.Tick
	if err := proto.Unmarshal(m.Value, &t); err != nil {
		if p.log != nil {
			p.log.Error("bad tick payload", "err", err)
		}
		p.pending.Mark(m)
		return nil
	}
	if p.merger.Add(&t, obs.TraceFromCtx(msgCtx)) && p.metrics != nil && p.metrics.MergedTicks != nil {
		p.metrics.MergedTicks.WithLabelValues().Inc()
	}
	if p.metrics != nil && p.metrics.Consumed != nil {
		p.metrics.Consumed.WithLabelValues().Inc()
	}
	p.pending.Mark(m)
	return nil
}

// Flush 刷出合并窗口中的最新快照：写 Redis 热快照并批量扇出到 ws_push 槽位分区。
func (p *TickPipeline) Flush(ctx context.Context) {
	items := p.merger.Flush()
	if len(items) == 0 {
		return
	}
	ticks := make([]*hqv1.Tick, len(items))
	traceByTick := make(map[*hqv1.Tick]string, len(items))
	nowMs := time.Now().UnixMilli()
	for i, it := range items {
		ticks[i] = it.Tick()
		traceByTick[it.Tick()] = it.TraceID()
		if p.metrics != nil && p.metrics.TickE2ELatency != nil {
			p.metrics.TickE2ELatency.WithLabelValues().Observe(TickE2ELatencyMs(nowMs, it.Tick().TimestampMs))
		}
	}
	if err := p.store.WriteSnapshots(ctx, ticks); err != nil {
		if p.metrics != nil && p.metrics.SnapErrs != nil {
			p.metrics.SnapErrs.WithLabelValues().Inc()
		}
		if p.log != nil {
			p.log.Error("write snapshots failed", "count", len(ticks), "err", err)
		}
	}
	symKeys := make([]string, 0, len(ticks))
	seen := make(map[string]struct{}, len(ticks))
	for _, t := range ticks {
		k := domain.SymbolKey(t.Market, t.Symbol)
		if _, ok := seen[k]; !ok {
			seen[k] = struct{}{}
			symKeys = append(symKeys, k)
		}
	}
	targetsBySym, err := p.router.Resolve(ctx, symKeys)
	if err != nil {
		if p.metrics != nil && p.metrics.RouteErrs != nil {
			p.metrics.RouteErrs.WithLabelValues().Inc()
		}
		if len(targetsBySym) == 0 {
			if p.log != nil {
				p.log.Error("resolve route failed", "err", err)
			}
			return
		}
		if p.log != nil {
			p.log.Warn("resolve route partially failed, publishing available targets", "err", err)
		}
	}
	batches := p.router.Fanout(ticks, targetsBySym)
	if len(batches) == 0 {
		return
	}
	records := make([]kafkax.ProtoRecord, 0, len(batches))
	keys := make([]string, 0, len(batches))
	batchCtx := ctx
	for tgt, bt := range batches {
		key := strconv.FormatUint(uint64(tgt.GatewaySlot), 10)
		traceID := ""
		if len(bt) > 0 {
			if tr := traceByTick[bt[0]]; tr != "" {
				traceID = tr
				if obs.TraceFromCtx(batchCtx) == "" {
					batchCtx = obs.WithTrace(batchCtx, tr)
				}
			}
		}
		wsMsg := &hqv1.WsPushMsg{
			GatewayId:   tgt.GatewayID,
			GatewaySlot: tgt.GatewaySlot,
			TraceId:     traceID,
			Payload:     &hqv1.WsPushMsg_Quotes{Quotes: &hqv1.QuoteBatch{Ticks: bt}},
		}
		records = append(records, kafkax.ProtoRecord{Key: key, Msg: wsMsg})
		keys = append(keys, key)
	}
	if err := publishBatchWithRetry(batchCtx, p.writer, p.kafkaExec, contract.TopicWsPush, records, p.log); err != nil {
		if p.log != nil {
			obs.LoggerWithTrace(batchCtx, p.log).Error("publish ws_push batch failed", "count", len(records), "err", err)
		}
		return
	}
	if p.metrics != nil && p.metrics.Published != nil {
		for _, key := range keys {
			p.metrics.Published.WithLabelValues(key).Inc()
		}
	}
}

func (p *TickPipeline) setQueueDepth(n int) {
	if p.metrics != nil && p.metrics.QueueDepth != nil {
		p.metrics.QueueDepth.WithLabelValues().Set(float64(n))
	}
}

func commitWithTimeout(reader *kafka.Reader, msgs []kafka.Message, log *slog.Logger) {
	if len(msgs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := reader.CommitMessages(ctx, msgs...); err != nil && log != nil {
		log.Warn("commit tick offset failed", "count", len(msgs), "err", err)
	}
}

func publishBatchWithRetry(
	ctx context.Context,
	w ProtoPublisher,
	exec *resilience.Executor,
	topic string,
	records []kafkax.ProtoRecord,
	log *slog.Logger,
) error {
	if len(records) == 0 {
		return nil
	}
	backoff := 200 * time.Millisecond
	for {
		err := exec.DoSync(ctx, func(cctx context.Context) error {
			return w.PublishProtoBatch(cctx, topic, records)
		})
		if err == nil {
			return nil
		}
		if log != nil {
			obs.LoggerWithTrace(ctx, log).Error("publish ws_push batch failed, retrying",
				"topic", topic, "count", len(records), "err", err, "backoff", backoff)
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

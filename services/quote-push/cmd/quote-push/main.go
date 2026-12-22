// quote-push 进程入口：消费 tick_raw，合并快照并扇出到 ws_push 固定槽位分区。
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/quote-push/internal/application"
	"github.com/hqpush/gate/services/quote-push/internal/config"
	"github.com/hqpush/gate/services/quote-push/internal/repository"
)

// protoPublisher 发布抽象（*kafkax.Writer 实现；单测可注入 fake）。
type protoPublisher interface {
	PublishProto(ctx context.Context, topic, key string, msg proto.Message) error
	PublishProtoBatch(ctx context.Context, topic string, records []kafkax.ProtoRecord) error
}

// snapshotStore 快照写入抽象（*repository.RedisStore 实现；单测可注入 fake）。
type snapshotStore interface {
	WriteSnapshots(ctx context.Context, ticks []*hqv1.Tick) error
}

// incKlinePublished 记录 K 线推送指标（按槽位 key 打点）。
func incKlinePublished(m *prometheus.CounterVec, key string) {
	m.WithLabelValues(key).Inc()
}

// tickE2ELatencyBuckets quote_push_tick_e2e_latency_ms 直方图桶（毫秒）。
var tickE2ELatencyBuckets = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2000}

// tickE2ELatencyMs 端到端延迟：now_ms - tick.TimestampMs。
// 未来时钟偏移/异常负延迟 clamp 为 0，避免 histogram 负值污染分位与告警。
func tickE2ELatencyMs(nowMs, tickTimestampMs int64) float64 {
	d := nowMs - tickTimestampMs
	if d < 0 {
		return 0
	}
	return float64(d)
}

// setQueueDepth 同步待刷/待扇出缓冲深度指标（保留旧指标名兼容存量看板）。
func setQueueDepth(queueDepth, legacy *prometheus.GaugeVec, n int) {
	d := float64(n)
	if queueDepth != nil {
		queueDepth.WithLabelValues().Set(d)
	}
	if legacy != nil {
		legacy.WithLabelValues().Set(d)
	}
}

// flushMetrics 可选指标注入，保持 flush 旧签名向后兼容（单测可不传）。
type flushMetrics struct {
	e2eLatency *prometheus.HistogramVec
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()
	shutdownTracing := obs.InitTracing(ctx, "quote-push")
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()
	log := obs.NewLogger("quote-push")
	metrics := obs.NewMetrics()
	resMetrics := resilience.NewMetrics(metrics.Registry)
	redisBreaker := resilience.NewBreaker("quote_push_redis", resilience.DefaultConfig(), resMetrics)
	kafkaBreaker := resilience.NewBreaker("quote_push_kafka", resilience.DefaultConfig(), resMetrics)

	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPass})
	defer rdb.Close()
	store := repository.NewRedisStore(rdb).WithBreaker(redisBreaker)

	writer := kafkax.NewWriter(cfg.KafkaBrokers, log)
	defer writer.Close()

	merger := application.NewMerger()
	router := application.NewRouter(store, 1*time.Second)

	consumed := metrics.Counter("quote_push_ticks_consumed_total", "消费的 tick 数")
	published := metrics.Counter("quote_push_ws_push_messages_total", "写入 ws_push 的消息数", "slot")
	snapErrs := metrics.Counter("quote_push_snapshot_errors_total", "Redis 快照写失败次数")
	routeErrs := metrics.Counter("quote_push_route_errors_total", "路由解析失败次数")
	klineConsumed := metrics.Counter("quote_push_klines_consumed_total", "消费的闭合 K 线数")
	klinePublished := metrics.Counter("quote_push_kline_ws_push_total", "K 线写入 ws_push 条数", "slot")
	klineCurErrs := metrics.Counter("quote_push_kline_cur_write_errors_total", "Redis kline:cur 写失败次数")
	pushQueueDepth := metrics.Gauge("quote_push_push_queue_depth", "待推送行情队列深度（合并窗口待 flush 标的数）")
	queueDepth := metrics.Gauge("quote_push_queue_depth", "待刷/待扇出缓冲深度（合并窗口待 flush 标的数）")
	tickE2ELatency := metrics.Histogram("quote_push_tick_e2e_latency_ms", "tick 端到端延迟（now_ms - tick.TimestampMs，毫秒）", tickE2ELatencyBuckets)
	mergedTicks := metrics.Counter("quote_push_merged_ticks_total", "行情合并省流 tick 数（同 symbol 合并/丢弃的 tick）")
	flushObs := flushMetrics{e2eLatency: tickE2ELatency}

	// 行情合并窗口 flush
	flushDone := make(chan struct{})
	go func() {
		defer close(flushDone)
		ticker := time.NewTicker(cfg.MergeWindow)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				setQueueDepth(queueDepth, pushQueueDepth, merger.Len())
				flush(ctx, merger, router, store, writer, kafkaBreaker, published, snapErrs, routeErrs, log, flushObs)
				setQueueDepth(queueDepth, pushQueueDepth, merger.Len())
			}
		}
	}()

	// tick_raw 消费循环（组消费、offset 批量提交）：
	// 消费侧只记录最高 offset（提交 m 即按分区推进到 m.Offset+1，覆盖其前全部消息），
	// 独立 committer 每周期提交一次 + 退出冲刷。逐条同步提交实测回放积压仅 ~200/s
	// （docs/12 U2 性能项）；tick 丢旧保新允许重复，崩溃回放至多一个提交窗口。
	reader := kafkax.NewReader(kafkax.ReaderConfig{
		Brokers: cfg.KafkaBrokers, Group: cfg.GroupID, Topic: contract.TopicTickRaw,
		StartFromLatest: true, // 新部署/新组不回放 3 天历史快照，避免启动风暴与过期行情
	})
	defer reader.Close()
	pending := &offsetPending{}
	consumeDone := make(chan struct{})
	go func() {
		defer close(consumeDone)
		backoff := 100 * time.Millisecond
		for {
			m, err := reader.FetchMessage(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Error("fetch tick failed", "err", err, "backoff", backoff)
				select {
				case <-ctx.Done():
					return
				case <-time.After(backoff):
				}
				if backoff < 2*time.Second {
					backoff *= 2
				}
				continue
			}
			backoff = 100 * time.Millisecond
			var t hqv1.Tick
			if err := proto.Unmarshal(m.Value, &t); err != nil {
				log.Error("bad tick payload", "err", err)
				// 解码失败属于不可恢复消息，跳过不进死信（tick 允许丢旧保新）；
				// offset 交给批量提交推进
				pending.Mark(m)
				continue
			}
			// trace 提取：x-trace-id 消息头 -> merger 随 tick 保留，flush 时尽力传播
			msgCtx := kafkax.ContextWithTrace(ctx, m)
			if merger.Add(&t, obs.TraceFromCtx(msgCtx)) {
				mergedTicks.WithLabelValues().Inc()
			}
			consumed.WithLabelValues().Inc()
			pending.Mark(m)
		}
	}()

	// offset 批量提交循环：每周期提交一次最高 offset（kafka-go Reader 并发安全）
	commitDone := make(chan struct{})
	go func() {
		defer close(commitDone)
		ticker := time.NewTicker(cfg.CommitInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if msgs := pending.Take(); len(msgs) > 0 {
					commitWithTimeout(reader, msgs, log)
				}
			}
		}
	}()

	// snapshot_kline 消费循环（B21）：周期闭合 K 线 → 路由扇出 ws_push（Kline payload）
	// + Redis kline:cur 当前 bar（订阅即回补的"当前值"）。低频（每 symbol 每周期 1 条/分钟）。
	klineDone := make(chan struct{})
	go func() {
		defer close(klineDone)
		reader := kafkax.NewReader(kafkax.ReaderConfig{
			Brokers: cfg.KafkaBrokers, Group: cfg.GroupID + "-kline", Topic: contract.TopicSnapshotKline,
			StartFromLatest: true,
		})
		defer reader.Close()
		backoff := 100 * time.Millisecond
		for {
			m, err := reader.FetchMessage(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Error("fetch kline failed", "err", err, "backoff", backoff)
				select {
				case <-ctx.Done():
					return
				case <-time.After(backoff):
				}
				if backoff < 2*time.Second {
					backoff *= 2
				}
				continue
			}
			backoff = 100 * time.Millisecond
			msgCtx := kafkax.ContextWithTrace(ctx, m)
			var k hqv1.Kline
			if err := proto.Unmarshal(m.Value, &k); err != nil {
				log.Error("bad kline payload", "err", err)
				commitWithTimeout(reader, []kafka.Message{m}, log)
				continue
			}
			klineConsumed.WithLabelValues().Inc()
			symKey := k.Market.String() + ":" + k.Symbol
			if err := store.WriteKlineCur(msgCtx, k.Market.String(), k.Symbol, int(k.PeriodMin), m.Value); err != nil {
				klineCurErrs.WithLabelValues().Inc()
				obs.LoggerWithTrace(msgCtx, log).Error("write kline cur failed",
					"market", k.Market.String(), "symbol", k.Symbol, "period", k.PeriodMin, "err", err)
			}
			var targets map[string][]application.Target
			for {
				var err error
				targets, err = router.Resolve(msgCtx, []string{symKey})
				if err == nil {
					break
				}
				if msgCtx.Err() != nil {
					return
				}
				routeErrs.WithLabelValues().Inc()
				log.Error("resolve kline route failed, retrying", "err", err)
				select {
				case <-msgCtx.Done():
					return
				case <-time.After(500 * time.Millisecond):
				}
			}
			publishOK := true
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
				if err := publishWithRetry(msgCtx, writer, kafkaBreaker, contract.TopicWsPush, key, wsMsg, log); err != nil {
					// ctx 取消退出：不提交当前 offset，重启后重放（ws 客户端按 bar 幂等覆盖）
					publishOK = false
					break
				}
				published.WithLabelValues(key).Inc()
				incKlinePublished(klinePublished, key)
			}
			if !publishOK {
				return
			}
			commitWithTimeout(reader, []kafka.Message{m}, log)
		}
	}()

	// 管理端口：健康检查与指标
	adminR := gin.New()
	adminR.Use(gin.Recovery())
	adminR.Use(obs.TraceGinMiddleware())
	metrics.RegisterGin(adminR, func(ctx context.Context) bool {
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return rdb.Ping(pctx).Err() == nil
	})
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: adminR, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("admin server failed", "err", err)
			stop()
		}
	}()
	log.Info("quote-push started", "merge_window", cfg.MergeWindow)

	<-ctx.Done()
	_ = srv.Close()
	// 退出顺序：先停消费循环 → 执行最后一次 flush() 冲刷残留窗口 → 再提交 pending offset。
	select {
	case <-consumeDone:
	case <-time.After(5 * time.Second):
	}
	select {
	case <-commitDone:
	case <-time.After(time.Second):
	}
	select {
	case <-klineDone:
	case <-time.After(2 * time.Second):
	}
	<-flushDone
	fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	flush(fctx, merger, router, store, writer, kafkaBreaker, published, snapErrs, routeErrs, log, flushObs)
	cancel()
	if msgs := pending.Take(); len(msgs) > 0 {
		commitWithTimeout(reader, msgs, log)
	}
	log.Info("quote-push stopped")
}

// commitWithTimeout 提交 offset：带上限的独立 context，防协调器卡死阻塞消费循环
// （tick 允许重复/丢失——提交失败仅记日志，消费继续；实机回归发现的停滞根因）。
func commitWithTimeout(reader *kafka.Reader, msgs []kafka.Message, log *slog.Logger) {
	if len(msgs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := reader.CommitMessages(ctx, msgs...); err != nil {
		log.Warn("commit tick offset failed (continue)", "count", len(msgs), "err", err)
	}
}

// publishWithRetry 发布失败原地退避重试直到成功或 ctx 取消：Kafka 瞬断时不跳过消息/静默丢 K 线。
func publishWithRetry(ctx context.Context, w protoPublisher, breaker *resilience.Breaker, topic, key string, msg proto.Message, log *slog.Logger) error {
	backoff := 200 * time.Millisecond
	for {
		err := breaker.Do(ctx, func(cctx context.Context) error {
			return w.PublishProto(cctx, topic, key, msg)
		})
		if err == nil {
			return nil
		} else {
			obs.LoggerWithTrace(ctx, log).Error("publish ws_push failed, retrying",
				"topic", topic, "key", key, "err", err, "backoff", backoff)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

// offsetPending 按分区保存最高 offset 的批量提交缓冲。
// Kafka offset 提交是分区维度：跨分区比较 offset 并只提交一条会漏提交其他分区，
// 重启后造成部分分区大量重复回放。
type offsetPending struct {
	mu     sync.Mutex
	byPart map[int]*kafka.Message
}

func (p *offsetPending) Mark(m kafka.Message) {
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

func (p *offsetPending) Take() []kafka.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.byPart) == 0 {
		return nil
	}
	out := make([]kafka.Message, 0, len(p.byPart))
	for _, m := range p.byPart {
		out = append(out, *m)
	}
	p.byPart = nil
	return out
}

// flush 合并窗口到期：写 Redis 快照并按槽位扇出 ws_push。
// trace 尽力传播：同一批 tick 可能来自多条链路，取批内首条 tick 的 trace_id。
func flush(
	ctx context.Context,
	merger *application.Merger,
	router *application.Router,
	store snapshotStore,
	writer protoPublisher,
	breaker *resilience.Breaker,
	published *prometheus.CounterVec,
	snapErrs, routeErrs *prometheus.CounterVec,
	log *slog.Logger,
	obsOpts ...flushMetrics,
) {
	items := merger.Flush()
	if len(items) == 0 {
		return
	}
	ticks := make([]*hqv1.Tick, len(items))
	traceByTick := make(map[*hqv1.Tick]string, len(items))
	var fm flushMetrics
	if len(obsOpts) > 0 {
		fm = obsOpts[0]
	}
	nowMs := time.Now().UnixMilli()
	for i, it := range items {
		ticks[i] = it.Tick()
		traceByTick[it.Tick()] = it.TraceID()
		if fm.e2eLatency != nil {
			fm.e2eLatency.WithLabelValues().Observe(tickE2ELatencyMs(nowMs, it.Tick().TimestampMs))
		}
	}
	if err := store.WriteSnapshots(ctx, ticks); err != nil {
		snapErrs.WithLabelValues().Inc()
		log.Error("write snapshots failed", "count", len(ticks), "err", err)
	}
	symKeys := make([]string, 0, len(ticks))
	seen := make(map[string]struct{}, len(ticks))
	for _, t := range ticks {
		k := t.Market.String() + ":" + t.Symbol
		if _, ok := seen[k]; !ok {
			seen[k] = struct{}{}
			symKeys = append(symKeys, k)
		}
	}
	targetsBySym, err := router.Resolve(ctx, symKeys)
	if err != nil {
		routeErrs.WithLabelValues().Inc()
		log.Error("resolve route failed", "err", err)
		return
	}
	batches := router.Fanout(ticks, targetsBySym)
	if len(batches) == 0 {
		return
	}
	records := make([]kafkax.ProtoRecord, 0, len(batches))
	keys := make([]string, 0, len(batches))
	batchCtx := ctx
	for tgt, bt := range batches {
		key := strconv.FormatUint(uint64(tgt.GatewaySlot), 10)
		// 批次 trace：首条 tick 的 trace_id（合并窗口内多链路时为尽力传播）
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
	if err := publishBatchWithRetry(batchCtx, writer, breaker, contract.TopicWsPush, records, log); err != nil {
		obs.LoggerWithTrace(batchCtx, log).Error("publish ws_push batch failed", "count", len(records), "err", err)
		return
	}
	for _, key := range keys {
		published.WithLabelValues(key).Inc()
	}
}

// publishBatchWithRetry 批量发布失败原地指数退避重试直到成功或 ctx 取消（保留熔断保护）。
func publishBatchWithRetry(ctx context.Context, w protoPublisher, breaker *resilience.Breaker, topic string, records []kafkax.ProtoRecord, log *slog.Logger) error {
	if len(records) == 0 {
		return nil
	}
	backoff := 200 * time.Millisecond
	for {
		err := breaker.Do(ctx, func(cctx context.Context) error {
			return w.PublishProtoBatch(cctx, topic, records)
		})
		if err == nil {
			return nil
		}
		obs.LoggerWithTrace(ctx, log).Error("publish ws_push batch failed, retrying",
			"topic", topic, "count", len(records), "err", err, "backoff", backoff)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

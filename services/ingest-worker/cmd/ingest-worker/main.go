// ingest-worker 进程入口：tick_raw → ClickHouse 明细幂等落库；alert_event → Doris 归档（可关）。
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/configx"
	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/ingest-worker/internal/config"
	"github.com/hqpush/gate/services/ingest-worker/internal/repository"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()
	configx.GuardProd([3]string{"INGEST_CLICKHOUSE_DSN", cfg.ClickHouseDSN, config.DefaultClickHouseDSN})
	shutdownTracing := obs.InitTracing(ctx, "ingest-worker")
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()
	log := obs.NewLogger("ingest-worker")
	metrics := obs.NewMetrics()

	ticksIn := metrics.Counter("ingest_ticks_consumed_total", "消费 tick 数")
	ticksWritten := metrics.Counter("ingest_ticks_written_total", "写入 ClickHouse 行数")
	writeErrs := metrics.Counter("ingest_write_errors_total", "写入失败次数")
	resMetrics := resilience.NewMetrics(metrics.Registry)
	ckBreaker := resilience.NewBreaker("ingest_clickhouse", resilience.DefaultConfig(), resMetrics)
	dorisBreaker := resilience.NewBreaker("ingest_doris", resilience.DefaultConfig(), resMetrics)

	deadWriter := kafkax.NewWriter(cfg.KafkaBrokers, log)

	holder := newCKHolder(ctx, cfg.ClickHouseDSN, log)
	if cfg.ClickHouseDSN != "" && holder.Get(ctx) == nil {
		log.Error("clickhouse unavailable at startup; will retry on flush", "dsn", cfg.ClickHouseDSN)
	}

	var doris *repository.DorisStore
	if cfg.DorisDSN != "" {
		var err error
		doris, err = repository.NewDorisStore(ctx, cfg.DorisDSN)
		if err != nil {
			log.Error("doris unavailable, archive disabled", "err", err)
		}
	}

	// 暴露 /healthz /readyz /metrics（docs/13 P0-4 & 探针补齐）
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(obs.TraceGinMiddleware())
	metrics.RegisterGin(r, func(context.Context) bool {
		return holder.Ready() && ckBreaker.State() != resilience.StateOpen
	})
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: r, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("metrics server failed", "addr", cfg.HTTPAddr, "err", err)
		}
	}()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		runTickIngest(ctx, cfg, holder, ckBreaker, deadWriter, log, ticksIn, ticksWritten, writeErrs)
	}()
	if doris != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runAlertArchive(ctx, cfg, doris, deadWriter, log, writeErrs, dorisBreaker)
		}()
	}
	if cfg.ClickHouseDSN != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runKlineArchive(ctx, cfg, holder, deadWriter, log, writeErrs, ckBreaker)
		}()
	}

	log.Info("ingest-worker started", "ck", holder.Ready(), "doris", cfg.DorisDSN != "")
	<-ctx.Done()
	// 先等三条链路各自完成最终 Flush 与 reader.Close，再释放共享连接/HTTP 服务
	wg.Wait()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = srv.Shutdown(shutdownCtx)
	cancel()
	if err := deadWriter.Close(); err != nil {
		log.Warn("close dead letter writer failed", "err", err)
	}
	holder.Close()
	if doris != nil {
		_ = doris.Close()
	}
	log.Info("ingest-worker stopped")
}

// deadLetterWriter 抽象死信投递，便于单测验证毒丸消息顺序与失败分支。
type deadLetterWriter interface {
	DeadLetter(ctx context.Context, sourceTopic string, orig kafka.Message, reason error)
}

// handlePoisonMessage 处理无法解码的毒丸消息：先 Flush 当前 batcher（同分区更早的有效消息），
// 只有 Flush 成功后才投递 DLQ 并提交该毒丸消息的 offset；Flush 失败时不投递也不提交，返回 false。
func handlePoisonMessage(ctx context.Context, sourceTopic string, m kafka.Message, decodeErr error,
	flush func(context.Context) bool, dlq deadLetterWriter, commit func([]kafka.Message)) bool {
	if !flush(ctx) {
		return false
	}
	dlq.DeadLetter(ctx, sourceTopic, m, decodeErr)
	if commit != nil {
		commit([]kafka.Message{m})
	}
	return true
}

// runTickIngest tick_raw → ClickHouse 主消费链路（由 WaitGroup 管理，退出时执行最终 Flush）。
func runTickIngest(ctx context.Context, cfg config.Config, holder *ckHolder, ckBreaker *resilience.Breaker,
	deadWriter *kafkax.Writer, log *slog.Logger,
	ticksIn, ticksWritten, writeErrs *prometheus.CounterVec) {
	reader := kafkax.NewReader(kafkax.ReaderConfig{
		Brokers: cfg.KafkaBrokers, Group: cfg.GroupID, Topic: contract.TopicTickRaw,
	})
	defer reader.Close()
	commit := commitMessages(reader, log)

	tickWriter := newBatcher[repository.TickRow](cfg.BatchSize, "insert ticks", log,
		func(wctx context.Context, rows []repository.TickRow) error {
			ck := holder.Get(wctx)
			if ck == nil {
				if cfg.ClickHouseDSN == "" {
					return nil // 未配置 CK：纯实时演示模式，丢弃 tick 只推进 offset
				}
				return errors.New("clickhouse unavailable")
			}
			if err := ckBreaker.Do(wctx, func(cctx context.Context) error {
				return ck.InsertTicks(cctx, rows, uint64(time.Now().UnixMicro()))
			}); err != nil {
				return err
			}
			ticksWritten.WithLabelValues().Add(float64(len(rows)))
			return nil
		},
		func() { writeErrs.WithLabelValues().Inc() },
	)

	// 定时 flush（与主消费循环通过 batcher 互斥；失败保留数据不丢 offset）
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Duration(cfg.FlushInterval) * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				close(done)
				return
			case <-ticker.C:
				tickWriter.Flush(ctx, commit)
			}
		}
	}()

	for {
		m, err := reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			log.Error("fetch tick_raw failed", "err", err)
			continue
		}
		var t hqv1.Tick
		if err := proto.Unmarshal(m.Value, &t); err != nil {
			log.Error("bad tick payload", "err", err)
			if !handlePoisonMessage(ctx, contract.TopicTickRaw, m, err,
				func(fctx context.Context) bool { return tickWriter.FlushWithRetry(fctx, commit) },
				deadWriter, commit) {
				break
			}
			continue
		}
		msgCtx := traceCtx(ctx, m, t.GetTraceId())
		full := tickWriter.Add(repository.TickRow{
			Market: t.Market.String(), Symbol: t.Symbol, TSMS: t.TimestampMs,
			LastPrice: t.LastPrice, Open: t.Open, High: t.High, Low: t.Low,
			PreClose: t.PreClose, Volume: t.Volume, Amount: t.Amount,
		}, m, obs.TraceFromCtx(msgCtx))
		ticksIn.WithLabelValues().Inc()
		if full {
			if !tickWriter.FlushWithRetry(ctx, commit) {
				break
			}
		}
	}
	<-done
	finalCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	tickWriter.Flush(finalCtx, commit)
	cancel()
}

// ckHolder 延迟连接/重连 ClickHouse：启动不可用或运行中恢复时由 flush 自动重建。
type ckHolder struct {
	mu      sync.Mutex
	dsn     string
	store   *repository.ClickHouseStore
	log     *slog.Logger
	lastErr time.Time
}

func newCKHolder(ctx context.Context, dsn string, log *slog.Logger) *ckHolder {
	h := &ckHolder{dsn: dsn, log: log}
	if dsn != "" {
		_ = h.Get(ctx)
	}
	return h
}

func (h *ckHolder) Get(ctx context.Context) *repository.ClickHouseStore {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.store != nil || h.dsn == "" {
		return h.store
	}
	if time.Since(h.lastErr) < 2*time.Second {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	store, err := repository.NewClickHouseStore(cctx, h.dsn)
	if err != nil {
		h.lastErr = time.Now()
		h.log.Warn("clickhouse connect failed", "err", err)
		return nil
	}
	h.store = store
	h.log.Info("clickhouse connected")
	return store
}

func (h *ckHolder) Ready() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.store != nil || h.dsn == ""
}

func (h *ckHolder) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.store != nil {
		_ = h.store.Close()
		h.store = nil
	}
}

// traceCtx 提取消息链路 trace：优先 Kafka header，缺失时回退 protobuf trace_id 字段。
func traceCtx(ctx context.Context, m kafka.Message, protoTraceID string) context.Context {
	c := kafkax.ContextWithTrace(ctx, m)
	if obs.TraceFromCtx(c) == "" && protoTraceID != "" {
		c = obs.WithTrace(c, protoTraceID)
	}
	return c
}

// runKlineArchive 消费 snapshot_kline 归档 ClickHouse kline_local（独立消费组，
// event_id=market:symbol:period:begin_ts 幂等，docs/04 §2/§4）。
func runKlineArchive(ctx context.Context, cfg config.Config, holder *ckHolder, deadWriter *kafkax.Writer,
	log *slog.Logger, writeErrs *prometheus.CounterVec, ckBreaker *resilience.Breaker) {
	reader := kafkax.NewReader(kafkax.ReaderConfig{
		Brokers: cfg.KafkaBrokers, Group: cfg.GroupID + "-kline", Topic: contract.TopicSnapshotKline,
	})
	defer reader.Close()
	commit := commitMessages(reader, log)
	b := newBatcher[repository.KlineRow](cfg.BatchSize, "archive snapshot_kline", log,
		func(wctx context.Context, rows []repository.KlineRow) error {
			ck := holder.Get(wctx)
			if ck == nil {
				return errors.New("clickhouse unavailable")
			}
			return ckBreaker.Do(wctx, func(cctx context.Context) error {
				return ck.InsertKlines(cctx, rows, uint64(time.Now().UnixMicro()))
			})
		},
		func() { writeErrs.WithLabelValues().Inc() },
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Duration(cfg.FlushInterval) * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				b.Flush(ctx, commit)
			}
		}
	}()
	for {
		m, err := reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			continue
		}
		var k hqv1.Kline
		if err := proto.Unmarshal(m.Value, &k); err != nil {
			log.Error("bad snapshot_kline payload", "err", err)
			if !handlePoisonMessage(ctx, contract.TopicSnapshotKline, m, err,
				func(fctx context.Context) bool { return b.FlushWithRetry(fctx, commit) },
				deadWriter, commit) {
				break
			}
			continue
		}
		msgCtx := traceCtx(ctx, m, k.GetTraceId())
		full := b.Add(repository.KlineRow{
			Market: k.Market.String(), Symbol: k.Symbol, PeriodMin: uint16(k.PeriodMin),
			BeginTS: k.BeginTsMs, Open: k.Open, High: k.High, Low: k.Low, Close: k.Close,
			Volume: k.Volume, Amount: k.Amount,
		}, m, obs.TraceFromCtx(msgCtx))
		if full {
			if !b.FlushWithRetry(ctx, commit) {
				break
			}
		}
	}
	<-done
	finalCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	b.Flush(finalCtx, commit)
	cancel()
}

// runAlertArchive 消费 alert_event 归档 Doris（独立消费组，幂等键 event_id）。
func runAlertArchive(ctx context.Context, cfg config.Config, doris *repository.DorisStore, deadWriter *kafkax.Writer,
	log *slog.Logger, writeErrs *prometheus.CounterVec, dorisBreaker *resilience.Breaker) {
	reader := kafkax.NewReader(kafkax.ReaderConfig{
		Brokers: cfg.KafkaBrokers, Group: cfg.GroupID + "-archive", Topic: contract.TopicAlertEvent,
	})
	defer reader.Close()
	commit := commitMessages(reader, log)
	b := newBatcher[repository.AlertEventRow](cfg.BatchSize, "archive alert_event", log,
		func(wctx context.Context, rows []repository.AlertEventRow) error {
			return dorisBreaker.Do(wctx, func(cctx context.Context) error {
				return doris.InsertAlertEvents(cctx, rows)
			})
		},
		func() { writeErrs.WithLabelValues().Inc() },
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Duration(cfg.FlushInterval) * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				b.Flush(ctx, commit)
			}
		}
	}()
	for {
		m, err := reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			continue
		}
		var evt hqv1.AlertEvent
		if err := proto.Unmarshal(m.Value, &evt); err != nil {
			log.Error("bad alert_event payload", "err", err)
			if !handlePoisonMessage(ctx, contract.TopicAlertEvent, m, err,
				func(fctx context.Context) bool { return b.FlushWithRetry(fctx, commit) },
				deadWriter, commit) {
				break
			}
			continue
		}
		msgCtx := traceCtx(ctx, m, evt.GetTraceId())
		full := b.Add(repository.AlertEventRow{
			EventID: evt.EventId, RuleID: evt.RuleId, Version: evt.Version,
			Market: evt.Market.String(), Symbol: evt.Symbol, Title: evt.Title,
			DetailJSON: evt.DetailJson, TriggerTS: evt.TriggerTs,
		}, m, obs.TraceFromCtx(msgCtx))
		if full {
			if !b.FlushWithRetry(ctx, commit) {
				break
			}
		}
	}
	<-done
	finalCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	b.Flush(finalCtx, commit)
	cancel()
}

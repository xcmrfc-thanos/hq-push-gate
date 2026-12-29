// Package main 为 ingest-worker 进程入口：装配存储、批处理流水线并编排优雅停机。
package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/hqpush/gate/packages/configx"
	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/ingest-worker/internal/application"
	"github.com/hqpush/gate/services/ingest-worker/internal/config"
	"github.com/hqpush/gate/services/ingest-worker/internal/domain"
	"github.com/hqpush/gate/services/ingest-worker/internal/infrastructure"
	"github.com/hqpush/gate/services/ingest-worker/internal/transport"
)

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
}

func run() error {
	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(rootCtx)
	defer cancel()

	cfg := config.Load()
	configx.GuardProd([3]string{"INGEST_CLICKHOUSE_DSN", cfg.ClickHouseDSN, config.DefaultClickHouseDSN})
	shutdownTracing := obs.InitTracing(ctx, "ingest-worker")
	defer func() {
		sctx, sCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer sCancel()
		_ = shutdownTracing(sctx)
	}()
	log := obs.NewLogger("ingest-worker")
	metrics := obs.NewMetrics()
	m := application.NewIngestMetrics(metrics)

	resMetrics := resilience.NewMetrics(metrics.Registry)
	ckBreaker := resilience.NewBreaker("ingest_clickhouse", resilience.DefaultConfig(), resMetrics)
	dorisBreaker := resilience.NewBreaker("ingest_doris", resilience.DefaultConfig(), resMetrics)
	ckExec, dorisExec := resilience.NewExecutor(0, ckBreaker), resilience.NewExecutor(0, dorisBreaker)

	deadWriter := kafkax.NewWriter(cfg.KafkaBrokers, log)
	defer func() { _ = deadWriter.Close() }()

	ckStore := infrastructure.NewLazyStore(ctx, "clickhouse", cfg.ClickHouseDSN, infrastructure.NewClickHouseStore, log)
	defer ckStore.Close()
	if cfg.ClickHouseDSN != "" && !ckStore.Ready() {
		log.Error("clickhouse unavailable at startup; will retry on flush", "dsn", infrastructure.SanitizeDSN(cfg.ClickHouseDSN))
	}
	var dorisStore *infrastructure.LazyStore[*infrastructure.DorisStore]
	if cfg.DorisDSN != "" {
		dorisStore = infrastructure.NewLazyStore(ctx, "doris", cfg.DorisDSN, infrastructure.NewDorisStore, log)
		defer dorisStore.Close()
		if !dorisStore.Ready() {
			log.Error("doris unavailable at startup; will retry on flush", "dsn", infrastructure.SanitizeDSN(cfg.DorisDSN))
		}
	}

	flushInterval := time.Duration(cfg.FlushInterval) * time.Millisecond
	var wg sync.WaitGroup
	application.StartPipeline(&wg, ctx, application.BatchPipelineConfig[domain.TickRow]{
		Brokers: cfg.KafkaBrokers, GroupID: cfg.GroupID, Topic: contract.TopicTickRaw,
		BatchSize: cfg.BatchSize, FlushInterval: flushInterval, Decode: application.DecodeTick,
		Sink: infrastructure.NewClickHouseTickSink(ckStore, ckExec), DLQ: deadWriter,
		Consumed: m.TicksIn, Written: m.TicksWritten, WriteErrs: m.WriteErrs, Log: log,
	})
	if cfg.ClickHouseDSN != "" {
		application.StartPipeline(&wg, ctx, application.BatchPipelineConfig[domain.KlineRow]{
			Brokers: cfg.KafkaBrokers, GroupID: cfg.GroupID + "-kline", Topic: contract.TopicSnapshotKline,
			BatchSize: cfg.BatchSize, FlushInterval: flushInterval, Decode: application.DecodeKline,
			Sink: infrastructure.NewClickHouseKlineSink(ckStore, ckExec), DLQ: deadWriter,
			Consumed: m.KlineIn, Written: m.KlineWritten, WriteErrs: m.WriteErrs, Log: log,
		})
	}
	if dorisStore != nil {
		application.StartPipeline(&wg, ctx, application.BatchPipelineConfig[domain.AlertEventRow]{
			Brokers: cfg.KafkaBrokers, GroupID: cfg.GroupID + "-archive", Topic: contract.TopicAlertEvent,
			BatchSize: cfg.BatchSize, FlushInterval: flushInterval, Decode: application.DecodeAlertEvent,
			Sink: infrastructure.NewDorisSink(dorisStore, dorisExec), DLQ: deadWriter,
			Consumed: m.AlertIn, Written: m.AlertWritten, WriteErrs: m.WriteErrs, Log: log,
		})
	}

	adminRouter := transport.NewRouter(metrics, func(context.Context) error {
		if !ckStore.Ready() || ckBreaker.State() == resilience.StateOpen {
			return errors.New("clickhouse not ready")
		}
		if dorisStore != nil && (!dorisStore.Ready() || dorisBreaker.State() == resilience.StateOpen) {
			return errors.New("doris not ready")
		}
		return nil
	})
	log.Info("ingest-worker started", "addr", cfg.HTTPAddr, "ck", ckStore.Ready(), "doris", dorisStore != nil)
	serveErr := httpx.ServeGraceful(ctx, cfg.HTTPAddr, adminRouter, log)
	cancel()
	wg.Wait()
	if serveErr != nil {
		log.Error("admin server failed", "err", serveErr)
		return serveErr
	}
	log.Info("ingest-worker stopped")
	return nil
}

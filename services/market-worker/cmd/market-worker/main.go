// Package main 为 market-worker 进程入口：统一编排实时行情推送（push）与 ClickHouse 批量落库（ingest/alert archive）。
package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/configx"
	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/market-worker/internal/application"
	"github.com/hqpush/gate/services/market-worker/internal/config"
	"github.com/hqpush/gate/services/market-worker/internal/domain"
	"github.com/hqpush/gate/services/market-worker/internal/engine"
	"github.com/hqpush/gate/services/market-worker/internal/infrastructure"
	"github.com/hqpush/gate/services/market-worker/internal/transport"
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

	log := obs.NewLogger("market-worker")
	cfg, err := config.Load()
	if err != nil {
		log.Error("invalid market-worker config", "err", err)
		return err
	}
	var guards [][3]string
	if cfg.EnablePush {
		guards = append(guards, [3]string{"MARKET_WORKER_REDIS_PASSWORD", cfg.RedisPass, ""})
	}
	if cfg.EnableIngest || cfg.EnableAlertArchive {
		guards = append(guards, [3]string{"MARKET_WORKER_CLICKHOUSE_DSN", cfg.ClickHouseDSN, config.DefaultClickHouseDSN})
	}
	if len(guards) > 0 {
		configx.GuardProd(guards...)
	}

	shutdownTracing := obs.InitTracing(ctx, "market-worker")
	defer func() {
		sctx, sCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer sCancel()
		_ = shutdownTracing(sctx)
	}()
	metrics := obs.NewMetrics()
	pushMetrics := application.NewPushMetrics(metrics)
	ingestMetrics := application.NewIngestMetrics(metrics)

	resMetrics := resilience.NewMetrics(metrics.Registry)
	writer := kafkax.NewWriter(cfg.KafkaBrokers, log)
	defer func() { _ = writer.Close() }()

	var (
		rdb          *redis.Client
		redisBreaker *resilience.Breaker
		kafkaBreaker *resilience.Breaker
		ckBreaker    *resilience.Breaker
		ckStore      *infrastructure.LazyStore[*infrastructure.ClickHouseStore]
		wg           sync.WaitGroup
	)

	if cfg.EnablePush {
		redisBreaker = resilience.NewBreaker("market_worker_redis", resilience.DefaultConfig(), resMetrics)
		kafkaBreaker = resilience.NewBreaker("market_worker_kafka", resilience.DefaultConfig(), resMetrics)
		redisExec := resilience.NewExecutor(0, redisBreaker)
		kafkaExec := resilience.NewExecutor(0, kafkaBreaker)

		rdb = redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPass})
		defer func() { _ = rdb.Close() }()
		store := infrastructure.NewRedisStore(rdb).WithExecutor(redisExec)

		merger := application.NewMerger()
		router := application.NewRouter(store, time.Second)
		pushGroup := cfg.GroupID + "-push"
		tickPipe := application.NewTickPipeline(
			cfg.KafkaBrokers, pushGroup, cfg.MergeWindow, cfg.CommitInterval,
			merger, router, store, writer, kafkaExec, pushMetrics, log,
		)
		klinePipe := application.NewKlinePipeline(
			cfg.KafkaBrokers, pushGroup, router, store, writer, kafkaExec, pushMetrics, log,
		)
		wg.Add(2)
		go func() { defer wg.Done(); tickPipe.Run(ctx) }()
		go func() { defer wg.Done(); klinePipe.Run(ctx) }()
	}

	if cfg.ComputeMode == config.ComputeModeGo {
		engineMetrics := engine.NewMetrics(metrics)
		var onceStore engine.OnceStore
		if rdb != nil {
			onceStore = engine.NewRedisOnceStore(rdb)
		} else if cfg.RedisAddr != "" {
			engineRDB := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPass})
			defer func() { _ = engineRDB.Close() }()
			onceStore = engine.NewRedisOnceStore(engineRDB)
		}
		engRunner := engine.NewRunner(engine.RunnerConfig{
			Brokers:      cfg.KafkaBrokers,
			GroupID:      cfg.EngineGroupID,
			PGDSN:        cfg.PGDSN,
			KlineGraceMS: cfg.KlineGraceMS,
			Writer:       writer,
			OnceStore:    onceStore,
			Metrics:      engineMetrics,
			Log:          log,
		})
		wg.Add(1)
		go func() { defer wg.Done(); engRunner.Run(ctx) }()
	}

	if cfg.EnableIngest || cfg.EnableAlertArchive {
		ckBreaker = resilience.NewBreaker("market_worker_clickhouse", resilience.DefaultConfig(), resMetrics)
		ckExec := resilience.NewExecutor(0, ckBreaker)
		ckStore = infrastructure.NewLazyStore(ctx, "clickhouse", cfg.ClickHouseDSN, infrastructure.NewClickHouseStore, log)
		defer ckStore.Close()
		if cfg.ClickHouseDSN != "" && !ckStore.Ready() {
			log.Error("clickhouse unavailable at startup; will retry on flush", "dsn", infrastructure.SanitizeDSN(cfg.ClickHouseDSN))
		}

		if cfg.EnableIngest {
			ingestGroup := cfg.GroupID + "-ingest"
			application.StartPipeline(&wg, ctx, application.BatchPipelineConfig[domain.TickRow]{
				Brokers: cfg.KafkaBrokers, GroupID: ingestGroup, Topic: contract.TopicTickRaw,
				BatchSize: cfg.BatchSize, FlushInterval: cfg.FlushInterval, Decode: application.DecodeTick,
				Sink: infrastructure.NewClickHouseTickSink(ckStore, ckExec), DLQ: writer,
				Consumed: ingestMetrics.TicksIn, Written: ingestMetrics.TicksWritten, WriteErrs: ingestMetrics.WriteErrs, Log: log,
			})
			if cfg.ClickHouseDSN != "" {
				application.StartPipeline(&wg, ctx, application.BatchPipelineConfig[domain.KlineRow]{
					Brokers: cfg.KafkaBrokers, GroupID: ingestGroup + "-kline", Topic: contract.TopicSnapshotKline,
					BatchSize: cfg.BatchSize, FlushInterval: cfg.FlushInterval, Decode: application.DecodeKline,
					Sink: infrastructure.NewClickHouseKlineSink(ckStore, ckExec), DLQ: writer,
					Consumed: ingestMetrics.KlineIn, Written: ingestMetrics.KlineWritten, WriteErrs: ingestMetrics.WriteErrs, Log: log,
				})
			}
		}
		if cfg.EnableAlertArchive && cfg.ClickHouseDSN != "" {
			application.StartPipeline(&wg, ctx, application.BatchPipelineConfig[domain.AlertEventRow]{
				Brokers: cfg.KafkaBrokers, GroupID: cfg.GroupID + "-alert-archive", Topic: contract.TopicAlertEvent,
				BatchSize: cfg.BatchSize, FlushInterval: cfg.FlushInterval, Decode: application.DecodeAlertEvent,
				Sink: infrastructure.NewClickHouseAlertSink(ckStore, ckExec), DLQ: writer,
				Consumed: ingestMetrics.AlertIn, Written: ingestMetrics.AlertWritten, WriteErrs: ingestMetrics.WriteErrs, Log: log,
			})
		}
	}

	adminRouter := transport.NewRouter(metrics, func(rctx context.Context) error {
		if cfg.EnablePush {
			if redisBreaker.State() == resilience.StateOpen {
				return errors.New("redis circuit open")
			}
			if kafkaBreaker.State() == resilience.StateOpen {
				return errors.New("kafka circuit open")
			}
			if err := rdb.Ping(rctx).Err(); err != nil {
				return err
			}
		}
		if ckStore != nil && (!ckStore.Ready() || ckBreaker.State() == resilience.StateOpen) {
			return errors.New("clickhouse not ready")
		}
		return nil
	})

	log.Info("market-worker started",
		"addr", cfg.HTTPAddr, "compute_mode", cfg.ComputeMode, "push", cfg.EnablePush,
		"ingest", cfg.EnableIngest, "alert_archive", cfg.EnableAlertArchive,
	)
	serveErr := httpx.ServeGraceful(ctx, cfg.HTTPAddr, adminRouter, log)
	cancel()
	wg.Wait()
	if serveErr != nil {
		log.Error("admin server failed", "err", serveErr)
		return serveErr
	}
	log.Info("market-worker stopped")
	return nil
}

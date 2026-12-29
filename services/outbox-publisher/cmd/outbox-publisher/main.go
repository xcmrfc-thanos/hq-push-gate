// outbox-publisher 进程入口：装配配置、仓储、策略处理器、后台协程与优雅停机 HTTP 服务。
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hqpush/gate/packages/configx"
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/outbox-publisher/internal/application"
	"github.com/hqpush/gate/services/outbox-publisher/internal/config"
	"github.com/hqpush/gate/services/outbox-publisher/internal/infrastructure/httpnotify"
	"github.com/hqpush/gate/services/outbox-publisher/internal/infrastructure/kafka"
	"github.com/hqpush/gate/services/outbox-publisher/internal/infrastructure/postgres"
	"github.com/hqpush/gate/services/outbox-publisher/internal/transport"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log := obs.NewLogger("outbox-publisher")
	if err := run(ctx, stop, log); err != nil {
		log.Error("outbox-publisher exited with error", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, stop context.CancelFunc, log *slog.Logger) error {
	cfg := config.Load()
	configx.GuardProd(
		[3]string{"OUTBOX_PUB_PG_DSN", cfg.PGDSN, config.DefaultPGDSN},
		[3]string{"HQ_INTERNAL_TOKEN", cfg.InternalToken, config.DefaultInternalToken},
	)

	shutdownTracing := obs.InitTracing(ctx, "outbox-publisher")
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()

	metrics := obs.NewMetrics()
	resMetrics := resilience.NewMetrics(metrics.Registry)
	pgBreaker := resilience.NewBreaker("outbox_postgres", resilience.DefaultConfig(), resMetrics)
	kafkaBreaker := resilience.NewBreaker("outbox_kafka", resilience.DefaultConfig(), resMetrics)
	notifyBreaker := resilience.NewBreaker("outbox_notify", resilience.DefaultConfig(), resMetrics)

	store, err := postgres.NewStore(cfg.PGDSN)
	if err != nil {
		return fmt.Errorf("open postgres: %w", err)
	}
	defer func() {
		if cerr := store.Close(); cerr != nil {
			log.Warn("close postgres failed", "err", cerr)
		}
	}()
	store.WithBreaker(pgBreaker)

	writer := kafkax.NewWriter(cfg.KafkaBrokers, log)
	defer func() {
		if cerr := writer.Close(); cerr != nil {
			log.Warn("close kafka writer failed", "err", cerr)
		}
	}()

	published := metrics.Counter("outbox_published_total", "成功发布的 outbox 事件数")
	failures := metrics.Counter("outbox_publish_failures_total", "发布失败次数")
	dead := metrics.Counter("outbox_dead_total", "超过重试上限的事件数")
	cleaned := metrics.Counter("outbox_cleanup_deleted_total", "清理的已发布 outbox 事件数")
	staleWrites := metrics.Counter("outbox_stale_write_total", "租约失效被乐观锁守卫丢弃的回写次数")

	notifyClient := httpnotify.NewClient(cfg.NotifyURL, cfg.InternalToken, nil)
	if !notifyClient.Configured() {
		log.Warn("USER_DATA_DELETE notify endpoint not configured; events will retry then dead-letter",
			"env", "HQ_NOTIFY_URL/HQ_INTERNAL_TOKEN")
	}

	handlers := application.DefaultHandlers(kafka.NewRulePublisher(writer), kafkaBreaker, notifyClient, notifyBreaker)
	processor := application.NewEventProcessor(store, log, handlers, cfg.PollInterval, application.Hooks{
		OnPublished:  func() { published.WithLabelValues().Inc() },
		OnFailure:    func() { failures.WithLabelValues().Inc() },
		OnDead:       func() { dead.WithLabelValues().Inc() },
		OnStaleWrite: func() { staleWrites.WithLabelValues().Inc() },
	})
	worker := application.NewWorker(store, processor, log, application.WorkerConfig{
		PollInterval:    cfg.PollInterval,
		BatchSize:       cfg.BatchSize,
		Retention:       cfg.Retention,
		CleanupInterval: cfg.CleanupInterval,
		CleanupBatch:    cfg.CleanupBatch,
	}, func(n int64) { cleaned.WithLabelValues().Add(float64(n)) })

	waitWorkers := worker.Start(ctx)
	engine := transport.NewEngine(metrics, store, pgBreaker, kafkaBreaker, notifyBreaker)
	log.Info("outbox-publisher started", "poll", cfg.PollInterval, "http", cfg.HTTPAddr)
	serveErr := httpx.ServeGraceful(ctx, cfg.HTTPAddr, engine, log)
	stop()
	waitWorkers()
	log.Info("outbox-publisher stopped")
	return serveErr
}

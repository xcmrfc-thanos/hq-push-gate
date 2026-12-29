// Command notify 启动告警收件箱与多渠道通知服务（纯依赖装配入口）。
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/configx"
	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/featureflags"
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/application/outbox"
	"github.com/hqpush/gate/services/notify/internal/config"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/repository"
	"github.com/hqpush/gate/services/notify/internal/transport"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()
	configx.GuardProd(
		[3]string{"NOTIFY_PG_DSN", cfg.PGDSN, config.DefaultPGDSN},
		[3]string{"NOTIFY_INTERNAL_TOKEN", cfg.InternalToken, config.DefaultInternalToken},
		[3]string{"NOTIFY_HOOK_SECRET", cfg.HookSecret, ""},
	)
	shutdownTracing := obs.InitTracing(ctx, "notify")
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()
	log, metrics := obs.NewLogger("notify"), obs.NewMetrics()
	resMetrics := resilience.NewMetrics(metrics.Registry)
	pgStore, err := repository.NewPGStore(cfg.PGDSN)
	if err != nil {
		log.Error("open postgres failed", "err", err)
		os.Exit(1)
	}
	defer pgStore.Close()
	pgBreaker := resilience.NewBreaker("notify_postgres", resilience.DefaultConfig(), resMetrics)
	pgStore.WithBreaker(pgBreaker)
	ring, err := secretx.LoadKeys()
	if err != nil {
		log.Warn("master keys not configured; encrypted db secrets and channels disabled fail-closed", "err", err)
	} else {
		pgStore.SetRing(ring)
	}
	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPass})
	defer rdb.Close()
	writer := kafkax.NewWriter(cfg.KafkaBrokers, log)
	defer writer.Close()

	prov := channel.NewConfigProvider(pgStore.DB(), ring, 30*time.Second)
	mailSender := channel.NewDynamicMailSender(prov, channel.MailConfig(cfg.Mail))
	smsSender := channel.NewDynamicSmsSender(prov, channel.SmsConfig(cfg.Sms))
	registry := channel.NewSenderRegistry(
		mailSender, smsSender, channel.NewWebhookSender(channel.WebhookTarget{}),
		channel.NewIMSender("dingtalk"), channel.NewIMSender("feishu"), channel.NewIMSender("wecom"),
	)
	breaker := channel.NewCircuitBreaker(rdb, channel.Limits{
		MailDaily: cfg.MailDailyLimit, SmsDaily: cfg.SmsDailyLimit,
		SmsUserDaily: cfg.SmsUserDailyLimit, MailUserDaily: cfg.MailUserDailyLimit,
	})
	ff := featureflags.New("FF", map[string]int{"notify_im_dispatch": 100, "notify_webhook_dispatch": 100})
	for _, flagErr := range ff.Errors() {
		log.Warn("feature flag config ignored", "err", flagErr)
	}

	dispatcher := application.NewDispatcher(pgStore, registry, breaker, application.DispatchConfig{MajorPct: cfg.MajorPct}, log, metrics).WithFeatureFlags(ff)
	dispatchCtx, cancelDispatch := context.WithCancel(context.Background())
	defer cancelDispatch()
	dispatcher.Start(dispatchCtx, cfg.DispatchWorkers, cfg.DispatchQueueSize)

	kafkaBreaker := resilience.NewBreaker("notify_kafka", resilience.DefaultConfig(), resMetrics)
	inbox := application.NewInboxService(
		repository.NewAlertStore(pgStore),
		repository.NewRedisRoute(rdb).WithBreaker(resilience.NewBreaker("notify_redis", resilience.DefaultConfig(), resMetrics)),
		repository.NewKafkaPublisherWithBreaker(writer, kafkaBreaker), log, metrics, contract.AlertWindowSec*time.Second,
	)
	inbox.SetDeliverHook(dispatcher.DispatchAsync)

	consumers := transport.NewAlertConsumer(transport.AlertConsumerConfig{
		Brokers: cfg.KafkaBrokers, GroupID: cfg.GroupID, RetryGroupID: cfg.RetryGroupID, MaxRetry: cfg.MaxRetry,
	}, inbox, writer, log, metrics)
	maint := application.NewMaintenanceRunner(pgStore, application.MaintenanceConfig{
		ExpireInterval: cfg.ExpireInterval, CleanupInterval: cfg.CleanupInterval, AlertWindow: contract.AlertWindowSec * time.Second,
		SendLogRetention: cfg.SendLogRetention, AlertRecordRetention: cfg.AlertRecordRetention, CleanupBatchLimit: cfg.CleanupBatchLimit,
	}, log, metrics)
	consumers.Start(ctx)
	maint.Start(ctx)

	outboxPublished := metrics.Counter("outbox_published_total", "成功发布的 outbox 事件数")
	outboxFailures := metrics.Counter("outbox_publish_failures_total", "发布失败次数")
	outboxDead := metrics.Counter("outbox_dead_total", "超过重试上限的事件数")
	outboxCleaned := metrics.Counter("outbox_cleanup_deleted_total", "清理的已发布 outbox 事件数")
	outboxStaleWrites := metrics.Counter("outbox_stale_write_total", "租约失效被乐观锁守卫丢弃的回写次数")

	var waitOutbox func()
	if cfg.OutboxEnabled {
		handlers := outbox.DefaultHandlers(repository.NewRulePublisher(writer), kafkaBreaker, pgStore, pgBreaker)
		processor := outbox.NewEventProcessor(pgStore, log, handlers, cfg.OutboxPollInterval, outbox.Hooks{
			OnPublished:  func() { outboxPublished.WithLabelValues().Inc() },
			OnFailure:    func() { outboxFailures.WithLabelValues().Inc() },
			OnDead:       func() { outboxDead.WithLabelValues().Inc() },
			OnStaleWrite: func() { outboxStaleWrites.WithLabelValues().Inc() },
		})
		outboxWorker := outbox.NewWorker(pgStore, processor, log, outbox.WorkerConfig{
			PollInterval:    cfg.OutboxPollInterval,
			BatchSize:       cfg.OutboxBatchSize,
			Retention:       cfg.OutboxRetention,
			CleanupInterval: cfg.OutboxCleanupInterval,
			CleanupBatch:    cfg.OutboxCleanupBatch,
		}, func(n int64) { outboxCleaned.WithLabelValues().Add(float64(n)) })
		waitOutbox = outboxWorker.Start(ctx)
	}

	mux := transport.NewInternalMux(application.NewPullService(pgStore, contract.AlertWindowSec*time.Second), pgStore, cfg.InternalToken, metrics, pgStore.Ping)
	transport.RegisterHookTest(mux, pgStore, cfg.InternalToken)
	transport.RegisterRadarHook(mux, pgStore, mailSender, cfg.InternalToken, transport.RadarHookDeps{Breaker: breaker, Registry: registry, Dispatcher: dispatcher, Log: log})
	transport.RegisterHooks(mux, pgStore, cfg.HookSecret, log, transport.WithHookRedis(rdb))
	transport.RegisterChannelAdmin(mux, transport.ChannelAdminDeps{DB: pgStore.DB(), Ring: ring, Prov: prov, Token: cfg.InternalToken})
	transport.RegisterUserData(mux, pgStore, cfg.InternalToken)

	log.Info("notify started", "addr", cfg.HTTPAddr, "outbox", cfg.OutboxEnabled)
	if err := httpx.ServeGraceful(ctx, cfg.HTTPAddr, mux, log); err != nil {
		log.Error("http server failed", "err", err)
	}
	if waitOutbox != nil {
		waitOutbox()
	}
	consumers.Wait()
	maint.Wait()
	cancelDispatch()
	dispatcher.Wait()
	log.Info("notify stopped")
}

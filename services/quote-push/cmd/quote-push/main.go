// Package main 为 quote-push 进程入口：完成配置加载、依赖装配、流水线启动与优雅停机。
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
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/quote-push/internal/application"
	"github.com/hqpush/gate/services/quote-push/internal/config"
	"github.com/hqpush/gate/services/quote-push/internal/infrastructure"
	"github.com/hqpush/gate/services/quote-push/internal/transport"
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
	configx.GuardProd([3]string{"QUOTE_PUSH_REDIS_PASSWORD", cfg.RedisPass, ""})
	shutdownTracing := obs.InitTracing(ctx, "quote-push")
	defer func() {
		sctx, sCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer sCancel()
		_ = shutdownTracing(sctx)
	}()
	log := obs.NewLogger("quote-push")
	metrics := obs.NewMetrics()
	pushMetrics := application.NewPushMetrics(metrics)

	resMetrics := resilience.NewMetrics(metrics.Registry)
	redisBreaker := resilience.NewBreaker("quote_push_redis", resilience.DefaultConfig(), resMetrics)
	kafkaBreaker := resilience.NewBreaker("quote_push_kafka", resilience.DefaultConfig(), resMetrics)
	redisExec := resilience.NewExecutor(0, redisBreaker)
	kafkaExec := resilience.NewExecutor(0, kafkaBreaker)

	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPass})
	defer func() { _ = rdb.Close() }()
	store := infrastructure.NewRedisStore(rdb).WithExecutor(redisExec)

	writer := kafkax.NewWriter(cfg.KafkaBrokers, log)
	defer func() { _ = writer.Close() }()

	merger := application.NewMerger()
	router := application.NewRouter(store, time.Second)
	tickPipe := application.NewTickPipeline(
		cfg.KafkaBrokers, cfg.GroupID, cfg.MergeWindow, cfg.CommitInterval,
		merger, router, store, writer, kafkaExec, pushMetrics, log,
	)
	klinePipe := application.NewKlinePipeline(
		cfg.KafkaBrokers, cfg.GroupID, router, store, writer, kafkaExec, pushMetrics, log,
	)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); tickPipe.Run(ctx) }()
	go func() { defer wg.Done(); klinePipe.Run(ctx) }()

	adminRouter := transport.NewRouter(metrics, func(rctx context.Context) error {
		if redisBreaker.State() == resilience.StateOpen {
			return errors.New("redis circuit open")
		}
		if kafkaBreaker.State() == resilience.StateOpen {
			return errors.New("kafka circuit open")
		}
		return rdb.Ping(rctx).Err()
	})

	log.Info("quote-push started", "addr", cfg.HTTPAddr, "merge_window", cfg.MergeWindow)
	serveErr := httpx.ServeGraceful(ctx, cfg.HTTPAddr, adminRouter, log)
	cancel()
	// 先等待所有消费/刷写协程退出并完成最终冲刷，再由 defer 关闭 Kafka writer 与 Redis 客户端。
	wg.Wait()
	if serveErr != nil {
		log.Error("admin server failed", "err", serveErr)
		return serveErr
	}
	log.Info("quote-push stopped")
	return nil
}

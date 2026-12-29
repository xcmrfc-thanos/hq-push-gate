// Package main 为 hq-gateway 进程入口：完成配置加载、依赖装配与信号停机编排。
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
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/hq-gateway/internal/application"
	"github.com/hqpush/gate/services/hq-gateway/internal/config"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source"
	"github.com/hqpush/gate/services/hq-gateway/internal/transport"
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
	configx.GuardProd(
		[3]string{"HQ_GATEWAY_INTERNAL_TOKEN", cfg.InternalToken, config.DefaultInternalToken},
		[3]string{"HQ_GATEWAY_INGEST_TOKEN", cfg.IngestToken, config.DefaultInternalToken},
	)
	shutdownTracing := obs.InitTracing(ctx, "hq-gateway")
	defer func() {
		sctx, sCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer sCancel()
		_ = shutdownTracing(sctx)
	}()
	log := obs.NewLogger("hq-gateway")
	metrics := obs.NewMetrics()

	writer := kafkax.NewWriter(cfg.KafkaBrokers, log)
	defer func() { _ = writer.Close() }()

	resMetrics := resilience.NewMetrics(metrics.Registry)
	kafkaBreaker := resilience.NewBreaker("hq_gateway_kafka", resilience.DefaultConfig(), resMetrics)
	publisher := infrastructure.NewKafkaTickPublisher(writer).
		WithExecutor(resilience.NewExecutor(0, kafkaBreaker))
	ingest := application.NewIngestService(publisher, log, metrics)

	src, failover := infrastructure.BuildMarketSource(infrastructure.NewSourceRegistry(), cfg, ingest, metrics, log)
	readyFn := func(context.Context) error {
		if kafkaBreaker.State() == resilience.StateOpen {
			return errors.New("kafka circuit open")
		}
		if failover != nil {
			if err := failover.HealthCheck(); err != nil {
				return err
			}
		}
		return nil
	}
	router := transport.NewRouter(ingest, cfg.MaxBatchTicks, metrics, readyFn, cfg.IngestToken, cfg.IngestRPS)
	transport.RegisterRum(router, cfg.Rum, metrics)

	var simCtrl transport.SimController
	var wg sync.WaitGroup
	if src != nil {
		if ctrl, ok := src.(transport.SimController); ok {
			simCtrl = ctrl
		} else if failover != nil {
			for _, candidate := range failover.Sources() {
				if ctrl, ok := candidate.(transport.SimController); ok {
					simCtrl = ctrl
					break
				}
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			source.RunWithRestart(ctx, src, log)
		}()
	}
	transport.RegisterBench(router, simCtrl, cfg.InternalToken)

	log.Info("hq-gateway started", "addr", cfg.HTTPAddr, "brokers", cfg.KafkaBrokers, "source", cfg.Source)
	serveErr := httpx.ServeGraceful(ctx, cfg.HTTPAddr, router, log)
	cancel()
	wg.Wait()
	if serveErr != nil {
		log.Error("http server failed", "err", serveErr)
		return serveErr
	}
	log.Info("hq-gateway stopped")
	return nil
}

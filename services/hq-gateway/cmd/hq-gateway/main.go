// hq-gateway 进程入口：行情源接入、标准化、发布 tick_raw。只做组装，不写业务逻辑。
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hqpush/gate/packages/configx"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/hq-gateway/internal/application"
	"github.com/hqpush/gate/services/hq-gateway/internal/config"
	"github.com/hqpush/gate/services/hq-gateway/internal/repository"
	"github.com/hqpush/gate/services/hq-gateway/internal/source"
	"github.com/hqpush/gate/services/hq-gateway/internal/source/eastmoney"
	"github.com/hqpush/gate/services/hq-gateway/internal/source/sim"
	"github.com/hqpush/gate/services/hq-gateway/internal/transport"
)

func main() {
	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(rootCtx)
	defer cancel()

	cfg := config.Load()
	configx.GuardProd(
		[3]string{"HQ_GATEWAY_INTERNAL_TOKEN", cfg.InternalToken, "dev-internal-token"},
		[3]string{"HQ_GATEWAY_INGEST_TOKEN", cfg.IngestToken, "dev-internal-token"},
	)
	shutdownTracing := obs.InitTracing(ctx, "hq-gateway")
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()
	log := obs.NewLogger("hq-gateway")
	metrics := obs.NewMetrics()

	writer := kafkax.NewWriter(cfg.KafkaBrokers, log)

	resMetrics := resilience.NewMetrics(metrics.Registry)
	kafkaBreaker := resilience.NewBreaker("hq_gateway_kafka", resilience.DefaultConfig(), resMetrics)
	ingest := application.NewIngestService(repository.NewKafkaTickPublisher(writer).WithBreaker(kafkaBreaker), log, metrics)
	router := transport.NewRouter(ingest, cfg.MaxBatchTicks, metrics,
		func() bool { return kafkaBreaker.State() != resilience.StateOpen },
		cfg.IngestToken, cfg.IngestRPS)

	// 内置主动拉取源（docs/09 §5.1：源与模拟源可配置切换）；HTTP 被动接入始终可用
	var simCtrl transport.SimController
	var wg sync.WaitGroup
	if src := buildSource(cfg, log, ingest); src != nil {
		if t, ok := src.(*sim.Ticker); ok {
			simCtrl = t
		}
		wg.Add(1)
		// 源韧性（B21 联调修复）：Kafka 瞬断导致 Run 返回错误时按指数退避重启源，
		// 网关不退出（行情接入是主链路入口，瞬断退出=数据中断）；ctx 取消才真正停止。
		go func() {
			defer wg.Done()
			backoff := time.Second
			for {
				if err := src.Run(ctx); err != nil {
					if ctx.Err() != nil {
						return
					}
					log.Error("source exited, restarting", "source", src.Name(), "err", err, "backoff", backoff)
					select {
					case <-time.After(backoff):
					case <-ctx.Done():
						return
					}
					backoff = min(backoff*2, 30*time.Second)
					continue
				}
				return
			}
		}()
	}
	transport.RegisterBench(router, simCtrl, cfg.InternalToken)

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           router, // trace/recovery 中间件已在 NewRouter 内挂载
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	log.Info("hq-gateway started", "addr", cfg.HTTPAddr, "brokers", cfg.KafkaBrokers, "source", cfg.Source)

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server failed", "err", err)
			stop()
		}
	}

	// 优雅退出顺序：取消源 ctx → HTTP drain → 等源 goroutine 退出 → 关闭 Kafka writer。
	cancel()
	stop()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	_ = srv.Shutdown(shutdownCtx)
	shutdownCancel()
	wg.Wait()
	_ = writer.Close()
	log.Info("hq-gateway stopped")
}

func buildSource(cfg config.Config, log *slog.Logger, ingest source.Ingest) source.Source {
	switch strings.ToLower(strings.TrimSpace(cfg.Source)) {
	case "eastmoney":
		return eastmoney.NewPoller(
			eastmoney.NewClient(), ingest, log,
			cfg.EastSymbols, cfg.EastInterval, cfg.EastMinGap, cfg.EastBackoff, cfg.EastBackoffMax,
			cfg.EastMaxBatch, cfg.EastSession,
		)
	case "sim":
		return sim.NewTicker(ingest, log, cfg.SimSymbols, cfg.SimRate, cfg.SimBatch)
	default: // off / 未知值：仅 HTTP 被动接入
		return nil
	}
}

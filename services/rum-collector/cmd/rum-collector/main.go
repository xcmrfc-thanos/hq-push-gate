// rum-collector 进程入口：接收前端 RUM 事件（页面加载、首屏、JS 错误、API 失败）并暴露 Prometheus 指标。
package main

import (
	"context"
	"errors"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/rum-collector/internal/config"
	"github.com/hqpush/gate/services/rum-collector/internal/transport"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()
	shutdownTracing := obs.InitTracing(ctx, "rum-collector")
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()
	log := obs.NewLogger("rum-collector")
	metrics := obs.NewMetrics()

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           transport.NewRouter(cfg, metrics),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	log.Info("rum-collector started", "addr", cfg.HTTPAddr, "allowed_origins", cfg.AllowedOrigins)

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server failed", "err", err)
			stop()
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	log.Info("rum-collector stopped")
}

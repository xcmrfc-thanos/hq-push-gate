// Package main 为 rum-collector 进程入口：装配配置、观测与路由并执行优雅停机。
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/rum-collector/internal/config"
	"github.com/hqpush/gate/services/rum-collector/internal/transport"
)

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
}

func run() error {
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
	router := transport.NewRouter(cfg, metrics)

	log.Info("rum-collector started", "addr", cfg.HTTPAddr, "allowed_origins", cfg.AllowedOrigins)
	if err := httpx.ServeGraceful(ctx, cfg.HTTPAddr, router, log); err != nil {
		log.Error("http server failed", "err", err)
		return err
	}
	log.Info("rum-collector stopped")
	return nil
}

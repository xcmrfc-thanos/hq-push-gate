// Package main 提供 ws-gateway 进程入口：仅做配置加载、依赖装配与信号驱动的优雅摘流编排。
package main

import (
	"context"
	"errors"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/configx"
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/ws-gateway/internal/application"
	"github.com/hqpush/gate/services/ws-gateway/internal/config"
	"github.com/hqpush/gate/services/ws-gateway/internal/infrastructure"
	"github.com/hqpush/gate/services/ws-gateway/internal/transport"
)

func main() {
	signalCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()
	configx.GuardProd(
		[3]string{"WS_GATEWAY_JWT_SECRET", cfg.JWTSecret, "dev-jwt-secret"},
		[3]string{"WS_GATEWAY_INTERNAL_TOKEN", cfg.InternalToken, "dev-internal-token"},
	)

	shutdownTracing := obs.InitTracing(context.Background(), "ws-gateway")
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()

	log := obs.NewLogger("ws-gateway")
	metrics := obs.NewMetrics()
	resMetrics := resilience.NewMetrics(metrics.Registry)
	redisBreaker := resilience.NewBreaker("ws_gateway_redis", resilience.DefaultConfig(), resMetrics)
	ackBreaker := resilience.NewBreaker("ws_gateway_ack", resilience.DefaultConfig(), resMetrics)

	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPass})
	defer rdb.Close()

	gm := application.NewGatewayMetrics(metrics, cfg.MaxConns)
	hub := application.NewHub(gm.Connections).WithSlowConsumerMetrics(func(tier, msgType string) {
		gm.SlowDrops.WithLabelValues(tier, msgType).Inc()
	})
	subIndexTTL := max(6*cfg.LeaseRenew, 30*time.Second)
	subIndex := application.NewSubIndex(rdb, cfg.GatewayID, subIndexTTL).WithBreaker(redisBreaker)
	acker := application.NewAckForwarder(cfg.NotifyURL, cfg.InternalToken, log).
		WithBreaker(ackBreaker).
		WithMetrics(func() { gm.AcksOk.WithLabelValues().Inc() }, func() { gm.AcksFailed.WithLabelValues().Inc() })
	offsets := infrastructure.NewOffsetStore(rdb).WithBreaker(redisBreaker)
	leaseMgr := application.NewLeaseManager(rdb, cfg.GatewayID, cfg.Slots, cfg.LeaseTTL, cfg.MaxSlots, log)

	ticketStore := infrastructure.NewRedisTicketStore(rdb).WithBreaker(redisBreaker)
	auth := transport.NewTicketAuth(transport.NewJWTAuth(cfg.JWTSecret), ticketStore)
	userVip := infrastructure.NewRedisUserVipStore(rdb).WithBreaker(redisBreaker)
	if cfg.BizEntitlementURL != "" && cfg.HQInternalToken != "" {
		userVip.WithEntitlementBreaker(infrastructure.NewEntitlementBreaker(resMetrics)).
			WithEntitlementFallback(cfg.BizEntitlementURL, cfg.HQInternalToken)
	}
	wsSrv := transport.NewWSServer(auth, subIndex, hub, acker, log, cfg.MaxSubs, cfg.FrameRate, userVip).
		WithConnectionLimit(cfg.MaxConns, func() { gm.ConnsRejected.WithLabelValues().Inc() }).
		WithMaxConnsPerUser(cfg.MaxConnsPerUser).
		WithKeepalive(cfg.PingInterval, cfg.ReadTimeout, func() { gm.PingsSent.WithLabelValues().Inc() }).
		WithPushLatencyMetrics(func(ms float64) { gm.PushLatency.WithLabelValues().Observe(ms) }).
		WithAllowedOrigins(cfg.AllowedOrigins)

	reconciler := application.NewEntitlementReconciler(userVip, hub, cfg.EntitleRecheck, log)
	runner := application.NewRunner(
		cfg.KafkaBrokers, cfg.GatewayID, cfg.LeaseRenew, cfg.DrainGrace,
		hub, subIndex, acker, offsets, leaseMgr, reconciler, gm, log,
	)
	runner.Start()

	var draining atomic.Bool
	r := httpx.NewGinEngine(metrics, func(ctx context.Context) error {
		if draining.Load() || len(leaseMgr.Held()) == 0 {
			return errors.New("not ready")
		}
		return rdb.Ping(ctx).Err()
	})
	r.GET("/ws", func(c *gin.Context) { wsSrv.ServeHTTP(c.Writer, c.Request) })

	httpCtx, cancelHTTP := context.WithCancel(context.Background())
	defer cancelHTTP()
	httpDone := make(chan struct{})
	go func() {
		defer close(httpDone)
		if err := httpx.ServeGraceful(httpCtx, cfg.HTTPAddr, r, log); err != nil {
			log.Error("http server failed", "err", err)
			stop()
		}
	}()
	log.Info("ws-gateway started", "gateway_id", cfg.GatewayID, "slots", cfg.Slots, "addr", cfg.HTTPAddr)

	<-signalCtx.Done()
	draining.Store(true)
	runner.Shutdown(wsSrv)
	cancelHTTP()
	<-httpDone
	log.Info("ws-gateway stopped")
}

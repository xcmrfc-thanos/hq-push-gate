// ws-gateway 进程入口：WS 鉴权接入、订阅索引、槽位租约消费、ACK 转发与优雅 drain。
package main

import (
	"context"
	"net/http"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/configx"
	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/ws-gateway/internal/application"
	"github.com/hqpush/gate/services/ws-gateway/internal/config"
	"github.com/hqpush/gate/services/ws-gateway/internal/repository"
	"github.com/hqpush/gate/services/ws-gateway/internal/transport"
)

func main() {
	signalCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// runCtx 控制租约续期/ACK 转发/心跳/复核器等后台组件（drain 宽限期内保持存活）；
	// consumerCtx 单独控制槽位消费者，摘流时先停消费者再释放租约。
	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	consumerCtx, cancelConsumers := context.WithCancel(context.Background())
	defer cancelConsumers()

	cfg := config.Load()
	configx.GuardProd([3]string{"WS_GATEWAY_JWT_SECRET", cfg.JWTSecret, "dev-jwt-secret"})
	shutdownTracing := obs.InitTracing(runCtx, "ws-gateway")
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()
	log := obs.NewLogger("ws-gateway")
	metrics := obs.NewMetrics()
	resMetrics := resilience.NewMetrics(metrics.Registry)
	redisBreaker := resilience.NewBreaker("ws_gateway_redis", resilience.DefaultConfig(), resMetrics)

	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPass})
	defer rdb.Close()

	slowDrops := metrics.Counter("ws_slow_consumer_drops_total", "慢消费者队列满丢弃数（按套餐档位与消息类型）", "tier", "msg_type")
	pushLatency := metrics.Histogram("ws_push_e2e_latency_ms", "行情/告警 WS 下行端到端延迟（毫秒）",
		[]float64{5, 10, 25, 50, 100, 250, 500, 1000, 1500, 3000, 5000, 10000})
	hub := application.NewHub(application.NewTotalGauge(
		metrics.Gauge("ws_connections", "当前实例 WS 在线连接数").WithLabelValues())).
		WithSlowConsumerMetrics(func(tier, msgType string) {
			slowDrops.WithLabelValues(tier, msgType).Inc()
		})
	quoteFrames := metrics.Counter("ws_quote_frames_total", "行情帧数")
	alertPushes := metrics.Counter("ws_alert_pushes_total", "告警推送数")
	klineFrames := metrics.Counter("ws_kline_frames_total", "K 线闭合推送数（B21）")
	staleSkipped := metrics.Counter("ws_stale_messages_total", "fencing 过滤的旧实例消息数")
	acksOk := metrics.Counter("ws_acks_forwarded_total", "成功转发的 ACK 数")
	acksFailed := metrics.Counter("ws_acks_failed_total", "转发失败的 ACK 数")
	connsRejected := metrics.Counter("ws_connections_rejected_total", "因实例连接上限或摘流拒绝的连接数")
	pingsSent := metrics.Counter("ws_pings_sent_total", "服务端主动发送的 keepalive ping 数")
	metrics.Gauge("ws_connection_limit", "单实例最大连接数配置").WithLabelValues().Set(float64(cfg.MaxConns))

	subIndex := application.NewSubIndex(rdb, cfg.GatewayID, 3*cfg.LeaseRenew)
	acker := application.NewAckForwarder(cfg.NotifyURL, cfg.InternalToken, log).
		WithMetrics(func() { acksOk.WithLabelValues().Inc() }, func() { acksFailed.WithLabelValues().Inc() })
	offsets := repository.NewOffsetStore(rdb).WithBreaker(redisBreaker)

	leaseMgr := application.NewLeaseManager(rdb, cfg.GatewayID, cfg.Slots, cfg.LeaseTTL, cfg.MaxSlots, log)

	// 槽位消费者按租约状态启停（扩缩容只调整租约，不创建/删除 Topic）
	var consumersMu sync.Mutex
	var consumersWG sync.WaitGroup
	stopping := false
	consumers := make(map[uint32]context.CancelFunc)
	startConsumer := func(slot uint32) {
		consumersMu.Lock()
		defer consumersMu.Unlock()
		if stopping {
			return
		}
		if _, ok := consumers[slot]; ok {
			return
		}
		cctx, cancel := context.WithCancel(consumerCtx)
		consumers[slot] = cancel
		c := application.NewSlotConsumer(cfg.KafkaBrokers, slot, cfg.GatewayID, offsets, hub, log).
			WithLeaseGuard(leaseMgr.ValidateOwnership).
			WithFencingToken(leaseMgr.FencingToken).
			WithMetrics(func() { staleSkipped.WithLabelValues().Inc() },
				func(n int) { quoteFrames.WithLabelValues().Add(float64(n)) },
				func() { alertPushes.WithLabelValues().Inc() },
				func(n int) { klineFrames.WithLabelValues().Add(float64(n)) })
		consumersWG.Add(1)
		go func() {
			defer consumersWG.Done()
			c.Run(cctx)
		}()
	}
	stopConsumer := func(slot uint32) {
		consumersMu.Lock()
		defer consumersMu.Unlock()
		if cancel, ok := consumers[slot]; ok {
			cancel()
			delete(consumers, slot)
		}
	}

	leaseMgr.OnAcquire = func(_ context.Context, slot uint32) { startConsumer(slot) }
	leaseMgr.OnLose = func(_ context.Context, slot uint32) { stopConsumer(slot) }
	leaseDone := make(chan struct{})
	go func() {
		defer close(leaseDone)
		leaseMgr.Run(runCtx, cfg.LeaseRenew)
	}()
	ackerDone := make(chan struct{})
	go func() {
		defer close(ackerDone)
		acker.Run(runCtx)
	}()

	// 心跳：conn:{userId} TTL 续期（心跳×3）
	go func() {
		ticker := time.NewTicker(cfg.LeaseRenew)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				// B22 修复：symkeys 传在线订阅集合——symgw 索引 15s TTL 需心跳续期，
				// 此前传 nil 导致长连接扇出 15s 后断流（quote-push 路由查不到实例）。
				_ = subIndex.Touch(runCtx, hub.UserIDs(), hub.Symbols())
			}
		}
	}()

	// 鉴权：用户 JWT + 开发者票据（tk_ 前缀，biz /open/v1/ws-ticket 签发，B18-3）
	auth := transport.NewTicketAuth(transport.NewJWTAuth(cfg.JWTSecret), repository.NewRedisTicketStore(rdb).WithBreaker(redisBreaker))
	userVip := repository.NewRedisUserVipStore(rdb).WithBreaker(redisBreaker)
	if cfg.BizEntitlementURL != "" && cfg.HQInternalToken != "" {
		userVip.WithEntitlementBreaker(repository.NewEntitlementBreaker(resMetrics)).
			WithEntitlementFallback(cfg.BizEntitlementURL, cfg.HQInternalToken)
	}
	wsSrv := transport.NewWSServer(auth, subIndex, hub, acker, log, cfg.MaxSubs, cfg.FrameRate, userVip).
		WithConnectionLimit(cfg.MaxConns, func() { connsRejected.WithLabelValues().Inc() }).
		WithMaxConnsPerUser(cfg.MaxConnsPerUser).
		WithKeepalive(cfg.PingInterval, cfg.ReadTimeout, func() { pingsSent.WithLabelValues().Inc() }).
		WithPushLatencyMetrics(func(ms float64) { pushLatency.WithLabelValues().Observe(ms) }).
		WithAllowedOrigins(cfg.AllowedOrigins)
	// B22 套餐复核器（ADR-040）：按在线 user_id 周期复核权益（走 Redis user_vip 缓存，免打库）
	go application.NewEntitlementReconciler(userVip, hub, cfg.EntitleRecheck, log).Run(runCtx)
	var draining atomic.Bool
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(obs.TraceGinMiddleware()) // trace_id + OTel Server Span（X-Trace-Id / W3C traceparent）
	// WS Upgrade：保持 gorilla/websocket ServeHTTP 不变，ctx 已由追踪中间件注入
	r.GET("/ws", func(c *gin.Context) {
		wsSrv.ServeHTTP(c.Writer, c.Request)
	})
	metrics.RegisterGin(r, func(ctx context.Context) bool {
		if draining.Load() || len(leaseMgr.Held()) == 0 {
			return false
		}
		// readyz 依赖检查有界：Redis Ping 最多等待 2s，避免探针悬挂。
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return rdb.Ping(pctx).Err() == nil
	})
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: r, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("http server failed", "err", err)
			stop()
		}
	}()
	log.Info("ws-gateway started", "gateway_id", cfg.GatewayID, "slots", cfg.Slots, "addr", cfg.HTTPAddr)

	<-signalCtx.Done()
	// 摘流顺序（docs/13 §一）：先 readyz=not-ready 并拒绝新连接，再通知在线客户端重连；
	// 等待 DrainGrace 期间保持 AckForwarder 存活处理在途 ACK。
	draining.Store(true)
	wsSrv.SetDraining()
	log.Info("ws-gateway draining", "active_conns", hub.Count())
	hub.DrainAll(func(c *application.Conn) {
		select {
		case c.SysCh <- wsproto.SysData{Code: "drain"}:
		default:
		}
	})
	// 主动向所有活跃连接发送 WS Close 帧，并等待 serveConn 完成 Unsubscribe 清理
	// （WaitGroup 追踪所有 Hijack 连接）；超时后强制关闭剩余连接再进入后续停机步骤。
	drainCtx, cancelDrain := context.WithTimeout(context.Background(), cfg.DrainGrace)
	remaining := wsSrv.Drain(drainCtx)
	cancelDrain()
	if remaining > 0 {
		log.Warn("ws connections did not drain within grace", "remaining", remaining, "active_conns", hub.Count())
	}

	// 1) 停 SlotConsumer（此时租约仍有效，退出冲刷 offset 可通过 fencing 校验）
	consumersMu.Lock()
	stopping = true
	for slot, cancel := range consumers {
		cancel()
		delete(consumers, slot)
	}
	consumersMu.Unlock()
	consumersStopped := make(chan struct{})
	go func() {
		consumersWG.Wait()
		close(consumersStopped)
	}()
	select {
	case <-consumersStopped:
	case <-time.After(5 * time.Second):
		log.Warn("slot consumers stop timeout")
	}

	// 2) 取消后台 ctx：租约 releaseAll → 排空 AckForwarder
	cancelRun()
	select {
	case <-leaseDone:
	case <-time.After(4 * time.Second):
		log.Warn("lease release timeout")
	}
	select {
	case <-ackerDone:
	case <-time.After(4 * time.Second):
		log.Warn("ack forwarder drain timeout")
	}

	// 3) 关闭 HTTP 服务
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = srv.Shutdown(sctx)
	cancel()
	log.Info("ws-gateway stopped")
}

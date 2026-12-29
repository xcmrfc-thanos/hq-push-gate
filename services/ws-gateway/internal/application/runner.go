package application

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/hqpush/gate/packages/contract/wsproto"
)

// Drainer WebSocket 接入层摘流接口（由 transport.WSServer 实现）。
type Drainer interface {
	SetDraining()
	Drain(ctx context.Context) int
}

// Runner 编排 ws-gateway 槽位消费者池与后台守护循环（租约、ACK 转发、索引续期、权益复核）的启停与优雅摘流。
type Runner struct {
	brokers    []string
	gatewayID  string
	leaseRenew time.Duration
	drainGrace time.Duration

	hub        *Hub
	subIndex   *SubIndex
	acker      *AckForwarder
	offsets    RedisOffsetStore
	leaseMgr   *LeaseManager
	reconciler *EntitlementReconciler
	metrics    *GatewayMetrics
	log        *slog.Logger

	runCtx          context.Context
	cancelRun       context.CancelFunc
	consumerCtx     context.Context
	cancelConsumers context.CancelFunc

	consumersMu sync.Mutex
	consumersWG sync.WaitGroup
	stopping    bool
	consumers   map[uint32]context.CancelFunc

	leaseDone chan struct{}
	ackerDone chan struct{}
	bgWG      sync.WaitGroup
}

// NewRunner 创建网关后台生命周期编排器。
func NewRunner(
	brokers []string, gatewayID string, leaseRenew, drainGrace time.Duration,
	hub *Hub, subIndex *SubIndex, acker *AckForwarder, offsets RedisOffsetStore,
	leaseMgr *LeaseManager, reconciler *EntitlementReconciler, metrics *GatewayMetrics, log *slog.Logger,
) *Runner {
	runCtx, cancelRun := context.WithCancel(context.Background())
	consumerCtx, cancelConsumers := context.WithCancel(context.Background())
	r := &Runner{
		brokers: brokers, gatewayID: gatewayID, leaseRenew: leaseRenew, drainGrace: drainGrace,
		hub: hub, subIndex: subIndex, acker: acker, offsets: offsets,
		leaseMgr: leaseMgr, reconciler: reconciler, metrics: metrics, log: log,
		runCtx: runCtx, cancelRun: cancelRun, consumerCtx: consumerCtx, cancelConsumers: cancelConsumers,
		consumers: make(map[uint32]context.CancelFunc),
		leaseDone: make(chan struct{}),
		ackerDone: make(chan struct{}),
	}
	leaseMgr.OnAcquire = func(_ context.Context, slot uint32) { r.startConsumer(slot) }
	leaseMgr.OnLose = func(_ context.Context, slot uint32) { r.stopConsumer(slot) }
	return r
}

// Start 启动租约管理、ACK 转发、心跳续期与套餐权益复核全部后台协程。
func (r *Runner) Start() {
	go func() {
		defer close(r.leaseDone)
		r.leaseMgr.Run(r.runCtx, r.leaseRenew)
	}()
	go func() {
		defer close(r.ackerDone)
		r.acker.Run(r.runCtx)
	}()
	r.bgWG.Add(1)
	go func() {
		defer r.bgWG.Done()
		r.runTouchLoop(r.runCtx)
	}()
	if r.reconciler != nil {
		r.bgWG.Add(1)
		go func() {
			defer r.bgWG.Done()
			r.reconciler.Run(r.runCtx)
		}()
	}
}

const touchShardPartitions = 4

func (r *Runner) runTouchLoop(ctx context.Context) {
	ticker := time.NewTicker(r.leaseRenew)
	defer ticker.Stop()
	const step = hubShards / touchShardPartitions
	part := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			start := part * step
			end := start + step
			part = (part + 1) % touchShardPartitions
			users := r.hub.UserIDsInShardRange(start, end)
			syms := r.hub.SymbolsInShardRange(start, end)
			if len(users) > 0 || len(syms) > 0 {
				_ = r.subIndex.Touch(ctx, users, syms)
			}
		}
	}
}

func (r *Runner) startConsumer(slot uint32) {
	r.consumersMu.Lock()
	defer r.consumersMu.Unlock()
	if r.stopping {
		return
	}
	if _, ok := r.consumers[slot]; ok {
		return
	}
	cctx, cancel := context.WithCancel(r.consumerCtx)
	r.consumers[slot] = cancel
	c := NewSlotConsumer(r.brokers, slot, r.gatewayID, r.offsets, r.hub, r.log).
		WithLeaseGuard(r.leaseMgr.ValidateOwnership).
		WithFencingToken(r.leaseMgr.FencingToken).
		WithMetrics(
			func() { r.metrics.StaleSkipped.WithLabelValues().Inc() },
			func(n int) { r.metrics.QuoteFrames.WithLabelValues().Add(float64(n)) },
			func() { r.metrics.AlertPushes.WithLabelValues().Inc() },
			func(n int) { r.metrics.KlineFrames.WithLabelValues().Add(float64(n)) },
		)
	r.consumersWG.Add(1)
	go func() {
		defer r.consumersWG.Done()
		c.Run(cctx)
	}()
}

func (r *Runner) stopConsumer(slot uint32) {
	r.consumersMu.Lock()
	defer r.consumersMu.Unlock()
	if cancel, ok := r.consumers[slot]; ok {
		cancel()
		delete(r.consumers, slot)
	}
}

// Shutdown 按严格顺序执行摘流：通知重连并排空 WS 连接 → 停止槽位消费者（保租约冲刷 offset）→ 释放租约并等待全部后台协程退出。
func (r *Runner) Shutdown(wsDrainer Drainer) {
	if wsDrainer != nil {
		wsDrainer.SetDraining()
	}
	r.log.Info("ws-gateway draining", "active_conns", r.hub.Count())
	r.hub.DrainAll(func(c *Conn) {
		select {
		case c.SysCh <- wsproto.SysData{Code: "drain"}:
		default:
		}
	})
	if wsDrainer != nil {
		drainCtx, cancelDrain := context.WithTimeout(context.Background(), r.drainGrace)
		remaining := wsDrainer.Drain(drainCtx)
		cancelDrain()
		if remaining > 0 {
			r.log.Warn("ws connections did not drain within grace", "remaining", remaining, "active_conns", r.hub.Count())
		}
	}

	// 1) 停止槽位消费者（此时租约仍有效，退出冲刷 offset 可通过 fencing 校验）。
	r.consumersMu.Lock()
	r.stopping = true
	for slot, cancel := range r.consumers {
		cancel()
		delete(r.consumers, slot)
	}
	r.consumersMu.Unlock()
	r.cancelConsumers()
	waitWithTimeout(&r.consumersWG, 5*time.Second, func() {
		r.log.Warn("slot consumers stop timeout")
	})

	// 2) 取消后台上下文：释放租约、排空 ACK 转发器并等待心跳续期与权益复核协程退出。
	r.cancelRun()
	waitChanTimeout(r.leaseDone, 4*time.Second, func() { r.log.Warn("lease release timeout") })
	waitChanTimeout(r.ackerDone, 4*time.Second, func() { r.log.Warn("ack forwarder drain timeout") })
	waitWithTimeout(&r.bgWG, 4*time.Second, func() { r.log.Warn("background workers stop timeout") })
}

func waitWithTimeout(wg *sync.WaitGroup, timeout time.Duration, onTimeout func()) {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	waitChanTimeout(done, timeout, onTimeout)
}

func waitChanTimeout(ch <-chan struct{}, timeout time.Duration, onTimeout func()) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		if onTimeout != nil {
			onTimeout()
		}
	}
}

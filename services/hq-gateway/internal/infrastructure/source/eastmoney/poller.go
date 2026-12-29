package eastmoney

import (
	"context"
	"log/slog"
	"math/rand"
	"time"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source"
)

const defaultMaxBatch = 80

var cstZone = time.FixedZone("CST", 8*3600)

// Poller 按固定周期轮询东财快照接口并将标准化 Tick 提交给 Ingest 端口。
// 内置相邻请求最小间隔与失败指数退避（含抖动），防上游频控限流。
type Poller struct {
	client      *Client
	ingest      source.Ingest
	log         *slog.Logger
	symbols     []string
	interval    time.Duration // 正常轮询周期
	minGap      time.Duration // 相邻 HTTP 请求最小间隔（频控）
	backoff     func(failures int) time.Duration
	maxBatch    int  // 单次请求 secid 数上限
	sessionGate bool // true 时仅在 A 股交易时段轮询
}

// NewPoller 创建东财快照轮询源。
func NewPoller(client *Client, ingest source.Ingest, log *slog.Logger, symbols []string,
	interval, minGap, backoffBase, backoffMax time.Duration, maxBatch int, sessionGate bool) *Poller {
	if client != nil && log != nil {
		client.SetLogger(log)
	}
	if maxBatch <= 0 {
		maxBatch = defaultMaxBatch
	}
	if interval <= 0 {
		interval = time.Second
	}
	return &Poller{
		client:      client,
		ingest:      ingest,
		log:         log,
		symbols:     symbols,
		interval:    interval,
		minGap:      minGap,
		backoff:     backoffFn(backoffBase, backoffMax),
		maxBatch:    maxBatch,
		sessionGate: sessionGate,
	}
}

func backoffFn(base, max time.Duration) func(int) time.Duration {
	if base <= 0 {
		base = time.Second
	}
	if max < base {
		max = base
	}
	return func(n int) time.Duration {
		d := base
		for i := 1; i < n && d < max; i++ {
			d *= 2
		}
		if d > max {
			d = max
		}
		wait := d + time.Duration(rand.Int63n(int64(d)/2+1))
		if wait > max {
			wait = max
		}
		return wait
	}
}

// inSession 判断时间 t 是否处于 A 股交易时段（CST 周一至五 09:20–11:36、12:55–15:06）。
func inSession(t time.Time) bool {
	cst := t.In(cstZone)
	switch cst.Weekday() {
	case time.Saturday, time.Sunday:
		return false
	}
	m := cst.Hour()*60 + cst.Minute()
	return (m >= 9*60+20 && m <= 11*60+36) || (m >= 12*60+55 && m <= 15*60+6)
}

// IsIdle 在启用交易时段门控且当前处于非交易时段时返回 true，避免 FailoverSource 误判静默切换。
func (p *Poller) IsIdle() bool {
	return p.sessionGate && !inSession(time.Now())
}

// Name 返回行情源策略名称 "eastmoney"。
func (p *Poller) Name() string { return "eastmoney" }

// Probe 对东财主源执行一次轻量快照探活（不写入 Ingest，不产生重复 tick），
// 供 FailoverSource 在备源运行期间定期探测主源恢复。
func (p *Poller) Probe(ctx context.Context) error {
	if p.client == nil || len(p.symbols) == 0 {
		return nil
	}
	end := p.maxBatch
	if end <= 0 || end > len(p.symbols) {
		end = len(p.symbols)
	}
	_, _, err := p.client.Snapshot(ctx, p.symbols[:end])
	return err
}

// Run 启动轮询主循环，失败按指数退避重试，直至 ctx 取消返回 nil。
func (p *Poller) Run(ctx context.Context) error {
	failures := 0
	for {
		wait := p.interval
		if failures > 0 {
			wait = p.backoff(failures)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}

		if p.sessionGate && !inSession(time.Now()) {
			continue
		}

		if err := p.pollOnce(ctx); err != nil {
			failures++
			if p.log != nil {
				p.log.Warn("eastmoney poll failed", "failures", failures, "err", err)
			}
			continue
		}
		if failures > 0 && p.log != nil {
			p.log.Info("eastmoney poll recovered", "after_failures", failures)
		}
		failures = 0
	}
}

func (p *Poller) pollOnce(ctx context.Context) error {
	batchSize := p.maxBatch
	if batchSize <= 0 {
		batchSize = defaultMaxBatch
	}
	for start := 0; start < len(p.symbols); start += batchSize {
		end := start + batchSize
		if end > len(p.symbols) {
			end = len(p.symbols)
		}
		if start > 0 && p.minGap > 0 {
			timer := time.NewTimer(p.minGap)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		batchCtx, tid := obs.EnsureTrace(ctx)
		ticks, _, err := p.client.Snapshot(batchCtx, p.symbols[start:end])
		if err != nil {
			return err
		}
		for _, t := range ticks {
			if t != nil {
				t.TraceId = tid
			}
		}
		if _, err := p.ingest.Ingest(batchCtx, ticks); err != nil {
			return err
		}
	}
	return nil
}

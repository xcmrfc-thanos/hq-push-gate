package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source"
)

const (
	defaultMaxConsecutiveErrors = 3
	defaultErrorRetryDelay      = time.Second
	defaultRecoveryInterval     = 30 * time.Second
	defaultProbeTimeout         = 5 * time.Second
	minStaleCheckInterval       = 5 * time.Millisecond
	maxStaleCheckInterval       = time.Second
)

// SessionAware 由支持交易时段休眠的行情源可选实现，非交易时段返回 true 以跳过静默容灾切换。
type SessionAware interface {
	IsIdle() bool
}

// FailoverConfig 定义 FailoverSource 装饰器的容灾切换与主源恢复探测参数。
type FailoverConfig struct {
	MaxConsecutiveErrors int                             // 触发切换的连续错误阈值（默认 3）
	ErrorRetryDelay      time.Duration                   // 未达切换阈值时的单源重试间隔（默认 1s）
	StaleTimeout         time.Duration                   // 行情流静默超时阈值；<=0 表示关闭静默检测
	RecoveryInterval     time.Duration                   // 备源运行期间探测主源恢复的周期（默认 30s）
	ProbeTimeout         time.Duration                   // 单次主源恢复探测超时上限（默认 5s）
	ProbeFn              func(ctx context.Context) error // 可选主源探活回调；为空时优先调用 domain.Prober
	Metrics              *obs.Metrics                    // 可选 Prometheus 指标注册表
	Log                  *slog.Logger                    // 可选结构化日志器
	Now                  func() time.Time                // 可选时钟注入（单测用）
}

// FailoverSource 主备行情源容灾装饰器：包装有序的 domain.MarketSource 列表（索引 0 为主源，其余为备源），
// 支持连续错误/行情静默自动切换、备源运行期周期探测主源恢复切回、/readyz 健康信号与 Prometheus 切换计数。
type FailoverSource struct {
	sources []domain.MarketSource
	cfg     FailoverConfig
	now     func() time.Time

	failoverTotal *prometheus.CounterVec
	activeGauge   *prometheus.GaugeVec
	healthyGauge  *prometheus.GaugeVec

	mu            sync.Mutex
	activeIdx     int
	healthy       bool
	consecErrors  int
	failedSources int
	lastErr       error
	lastTickAt    time.Time
}

// NewFailoverSource 创建主备容灾行情源装饰器，自动过滤 nil 源并归一化默认参数。
func NewFailoverSource(sources []domain.MarketSource, cfg FailoverConfig) *FailoverSource {
	filtered := make([]domain.MarketSource, 0, len(sources))
	for _, s := range sources {
		if s != nil {
			filtered = append(filtered, s)
		}
	}
	if cfg.MaxConsecutiveErrors <= 0 {
		cfg.MaxConsecutiveErrors = defaultMaxConsecutiveErrors
	}
	if cfg.ErrorRetryDelay <= 0 {
		cfg.ErrorRetryDelay = defaultErrorRetryDelay
	}
	if cfg.RecoveryInterval <= 0 {
		cfg.RecoveryInterval = defaultRecoveryInterval
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = defaultProbeTimeout
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	f := &FailoverSource{
		sources: filtered,
		cfg:     cfg,
		now:     nowFn,
		healthy: len(filtered) > 0,
	}
	if cfg.Metrics != nil {
		f.failoverTotal = cfg.Metrics.Counter(
			"hq_gateway_source_failover_total",
			"行情源主备切换与恢复次数",
			"from", "to", "reason",
		)
		f.activeGauge = cfg.Metrics.Gauge(
			"hq_gateway_source_active",
			"当前激活的行情源标识（1=激活, 0=待机）",
			"source",
		)
		f.healthyGauge = cfg.Metrics.Gauge(
			"hq_gateway_source_healthy",
			"主备行情源组整体健康状态（1=健康, 0=全部异常）",
		)
		f.setHealthyMetric(f.healthy)
		if len(filtered) > 0 {
			f.setActiveMetric(0)
		}
	}
	return f
}

// Name 返回装饰器可读名称（如 "failover(eastmoney,sim)"）。
func (f *FailoverSource) Name() string {
	if len(f.sources) == 0 {
		return "failover"
	}
	names := make([]string, len(f.sources))
	for i, s := range f.sources {
		names[i] = s.Name()
	}
	return "failover(" + strings.Join(names, ",") + ")"
}

// RecordTick 通知装饰器当前行情源产生了有效 tick，刷新活跃时间戳并恢复健康标记。
func (f *FailoverSource) RecordTick() {
	now := f.now()
	f.mu.Lock()
	f.lastTickAt = now
	f.consecErrors = 0
	f.failedSources = 0
	f.lastErr = nil
	f.healthy = true
	f.mu.Unlock()
	f.setHealthyMetric(true)
}

type observedIngest struct {
	next   source.Ingest
	onTick func()
}

func (o *observedIngest) Ingest(ctx context.Context, ticks []*domain.Tick) (int, error) {
	rejected, err := o.next.Ingest(ctx, ticks)
	if err == nil && len(ticks) > rejected && o.onTick != nil {
		o.onTick()
	}
	return rejected, err
}

// HealthCheck 返回当前行情源组健康检查结果，可直接挂载到 /readyz 探针。
func (f *FailoverSource) HealthCheck() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sources) == 0 {
		return errors.New("no market sources configured")
	}
	if !f.healthy {
		if f.lastErr != nil {
			return fmt.Errorf("market sources unhealthy: %w", f.lastErr)
		}
		return errors.New("market sources unhealthy")
	}
	return nil
}

// Healthy 返回行情源组当前是否处于健康状态。
func (f *FailoverSource) Healthy() bool { return f.HealthCheck() == nil }

// Degraded 返回当前是否运行在备源上（activeIdx > 0）。
func (f *FailoverSource) Degraded() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activeIdx > 0
}

// ActiveIndex 返回当前激活行情源的下标。
func (f *FailoverSource) ActiveIndex() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activeIdx
}

// ActiveName 返回当前激活行情源的名称。
func (f *FailoverSource) ActiveName() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.activeIdx < 0 || f.activeIdx >= len(f.sources) {
		return ""
	}
	return f.sources[f.activeIdx].Name()
}

// Sources 返回底层受管行情源列表的浅拷贝（用于外层按能力接口发现 SimController 等）。
func (f *FailoverSource) Sources() []domain.MarketSource {
	out := make([]domain.MarketSource, len(f.sources))
	copy(out, f.sources)
	return out
}

// Run 启动主备行情源编排主循环，直至 ctx 取消或当前激活源正常返回 nil。
func (f *FailoverSource) Run(ctx context.Context) error {
	if len(f.sources) == 0 {
		return nil
	}
	for ctx.Err() == nil {
		idx := f.ActiveIndex()
		activeSrc := f.sources[idx]
		f.setActiveMetric(idx)

		runStart := f.now()
		f.mu.Lock()
		if f.lastTickAt.Before(runStart) {
			f.lastTickAt = runStart
		}
		f.mu.Unlock()

		nextAction, retryDelay := f.runActive(ctx, idx, activeSrc)
		if nextAction == actionStop {
			return nil
		}
		if retryDelay > 0 && !sleepCtx(ctx, retryDelay) {
			return nil
		}
	}
	return nil
}

type failoverAction int

const (
	actionStop failoverAction = iota
	actionContinue
)

func (f *FailoverSource) runActive(ctx context.Context, idx int, activeSrc domain.MarketSource) (failoverAction, time.Duration) {
	runCtx, runCancel := context.WithCancel(ctx)
	errCh := make(chan error, 1)
	go func() {
		errCh <- activeSrc.Run(runCtx)
	}()

	var staleTicker *time.Ticker
	var staleC <-chan time.Time
	if f.cfg.StaleTimeout > 0 {
		checkEvery := min(max(f.cfg.StaleTimeout/4, minStaleCheckInterval), maxStaleCheckInterval)
		staleTicker = time.NewTicker(checkEvery)
		defer staleTicker.Stop()
		staleC = staleTicker.C
	}

	var recoveryTicker *time.Ticker
	var recoveryC <-chan time.Time
	if idx != 0 && f.cfg.RecoveryInterval > 0 {
		recoveryTicker = time.NewTicker(f.cfg.RecoveryInterval)
		defer recoveryTicker.Stop()
		recoveryC = recoveryTicker.C
	}

	probeCh := make(chan bool, 1)
	probeRunning := false
	stopAndDrain := func() {
		runCancel()
		<-errCh
		if probeRunning {
			<-probeCh
			probeRunning = false
		}
	}

	for {
		select {
		case <-ctx.Done():
			stopAndDrain()
			return actionStop, 0

		case err := <-errCh:
			runCancel()
			if probeRunning {
				<-probeCh
				probeRunning = false
			}
			if ctx.Err() != nil || err == nil {
				return actionStop, 0
			}
			return actionContinue, f.handleSourceError(idx, activeSrc, err)

		case <-staleC:
			if sa, ok := activeSrc.(SessionAware); ok && sa.IsIdle() {
				now := f.now()
				f.mu.Lock()
				f.lastTickAt = now
				f.mu.Unlock()
				continue
			}
			f.mu.Lock()
			idleFor := f.now().Sub(f.lastTickAt)
			f.mu.Unlock()
			if idleFor < f.cfg.StaleTimeout {
				continue
			}
			stopAndDrain()
			if ctx.Err() != nil {
				return actionStop, 0
			}
			f.handleStale(idx, activeSrc)
			return actionContinue, 0

		case <-recoveryC:
			if !probeRunning {
				probeRunning = true
				go func() {
					probeCh <- f.probePrimary(runCtx)
				}()
			}

		case recovered := <-probeCh:
			probeRunning = false
			if !recovered {
				continue
			}
			stopAndDrain()
			if ctx.Err() != nil {
				return actionStop, 0
			}
			f.switchToPrimary(activeSrc)
			return actionContinue, 0
		}
	}
}

func (f *FailoverSource) handleSourceError(idx int, activeSrc domain.MarketSource, err error) time.Duration {
	f.mu.Lock()
	f.consecErrors++
	f.lastErr = err
	reached := f.consecErrors >= f.cfg.MaxConsecutiveErrors
	if !reached {
		consec := f.consecErrors
		f.mu.Unlock()
		if f.cfg.Log != nil {
			f.cfg.Log.Warn("market source error, retrying",
				"source", activeSrc.Name(), "consecutive_errors", consec, "err", err)
		}
		return f.cfg.ErrorRetryDelay
	}
	f.consecErrors = 0
	f.failedSources++
	unhealthy := f.failedSources >= len(f.sources)
	if unhealthy {
		f.healthy = false
	}
	nextIdx := (idx + 1) % len(f.sources)
	f.activeIdx = nextIdx
	f.mu.Unlock()

	if unhealthy {
		f.setHealthyMetric(false)
	}
	if len(f.sources) == 1 {
		if f.cfg.Log != nil {
			f.cfg.Log.Error("market source unhealthy, retrying", "source", activeSrc.Name(), "err", err)
		}
		return f.cfg.ErrorRetryDelay
	}
	nextName := f.sources[nextIdx].Name()
	f.recordFailover(activeSrc.Name(), nextName, "error")
	if f.cfg.Log != nil {
		f.cfg.Log.Warn("market source failover triggered",
			"from", activeSrc.Name(), "to", nextName, "reason", "error", "err", err)
	}
	return 0
}

func (f *FailoverSource) handleStale(idx int, activeSrc domain.MarketSource) {
	f.mu.Lock()
	f.consecErrors = 0
	f.lastErr = fmt.Errorf("source %s stale for %s", activeSrc.Name(), f.cfg.StaleTimeout)
	f.failedSources++
	unhealthy := f.failedSources >= len(f.sources)
	if unhealthy {
		f.healthy = false
	}
	nextIdx := (idx + 1) % len(f.sources)
	f.activeIdx = nextIdx
	f.mu.Unlock()

	if unhealthy {
		f.setHealthyMetric(false)
	}
	if len(f.sources) == 1 {
		if f.cfg.Log != nil {
			f.cfg.Log.Error("market source stale, restarting", "source", activeSrc.Name(), "stale_timeout", f.cfg.StaleTimeout)
		}
		return
	}
	nextName := f.sources[nextIdx].Name()
	f.recordFailover(activeSrc.Name(), nextName, "stale")
	if f.cfg.Log != nil {
		f.cfg.Log.Warn("market source failover triggered",
			"from", activeSrc.Name(), "to", nextName, "reason", "stale", "stale_timeout", f.cfg.StaleTimeout)
	}
}

func (f *FailoverSource) switchToPrimary(activeSrc domain.MarketSource) {
	f.mu.Lock()
	f.activeIdx = 0
	f.consecErrors = 0
	f.failedSources = 0
	f.lastErr = nil
	f.healthy = true
	f.mu.Unlock()

	f.setHealthyMetric(true)
	primaryName := f.sources[0].Name()
	f.recordFailover(activeSrc.Name(), primaryName, "recovery")
	if f.cfg.Log != nil {
		f.cfg.Log.Info("market primary source recovered, switching back",
			"from", activeSrc.Name(), "to", primaryName)
	}
}

func (f *FailoverSource) probePrimary(parentCtx context.Context) bool {
	if len(f.sources) == 0 || parentCtx.Err() != nil {
		return false
	}
	probeCtx, cancel := context.WithTimeout(parentCtx, f.cfg.ProbeTimeout)
	defer cancel()

	if f.cfg.ProbeFn != nil {
		return f.cfg.ProbeFn(probeCtx) == nil
	}
	primary := f.sources[0]
	if prober, ok := primary.(domain.Prober); ok {
		return prober.Probe(probeCtx) == nil
	}
	err := primary.Run(probeCtx)
	if parentCtx.Err() != nil {
		return false
	}
	return err == nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

func (f *FailoverSource) recordFailover(from, to, reason string) {
	if f.failoverTotal != nil {
		f.failoverTotal.WithLabelValues(from, to, reason).Inc()
	}
}

func (f *FailoverSource) setActiveMetric(activeIdx int) {
	if f.activeGauge == nil {
		return
	}
	for i, s := range f.sources {
		v := 0.0
		if i == activeIdx {
			v = 1.0
		}
		f.activeGauge.WithLabelValues(s.Name()).Set(v)
	}
}

func (f *FailoverSource) setHealthyMetric(ok bool) {
	if f.healthyGauge == nil {
		return
	}
	if ok {
		f.healthyGauge.WithLabelValues().Set(1)
		return
	}
	f.healthyGauge.WithLabelValues().Set(0)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

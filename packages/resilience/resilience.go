// Package resilience 提供服务级轻量韧性原语：超时包装（Call）与熔断器（Breaker），
// 并暴露 Prometheus 指标（调用结果、拒绝数、状态与耗时）。
//
// 熔断口径（见 docs/architecture/07-adr.md）：
//   - Closed：正常放行，连续失败达到阈值后转 Open；
//   - Open：冷却期内直接拒绝（ErrOpen），冷却期满转 HalfOpen；
//   - HalfOpen：允许有限探测请求，成功即闭合，失败立即重新 Open。
//
// 熔断器只统计真实失败（含超时）；调用方主动取消（context.Canceled）不计入失败。
package resilience

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	// ErrOpen 熔断器处于 Open 状态，请求被快速拒绝。
	ErrOpen = errors.New("resilience: circuit open")
	// ErrTimeout 调用超过配置的超时时间。
	ErrTimeout = errors.New("resilience: call timeout")
)

// State 熔断器状态。
type State int

// 熔断器状态常量。
const (
	// StateClosed 闭合态，正常放行请求。
	StateClosed State = iota
	// StateHalfOpen 半开态，放行有限探测请求以验证依赖恢复。
	StateHalfOpen
	// StateOpen 熔断打开态，冷却期内快速拒绝请求。
	StateOpen
)

// String 返回熔断器状态的可读名称（closed / half_open / open）。
func (s State) String() string {
	switch s {
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half_open"
	default:
		return "closed"
	}
}

// Config 熔断器配置。零值字段使用安全默认值。
type Config struct {
	MaxFailures int           // 连续失败阈值，默认 5
	OpenTimeout time.Duration // Open 冷却时长，默认 10s
	HalfOpenMax int           // 半开状态允许的并发探测数，默认 1
	Timeout     time.Duration // 单次调用超时，默认 5s；<=0 表示不额外设置超时
}

// DefaultConfig 通用默认配置。
func DefaultConfig() Config {
	return Config{
		MaxFailures: 5,
		OpenTimeout: 10 * time.Second,
		HalfOpenMax: 1,
		Timeout:     5 * time.Second,
	}
}

// Metrics 熔断器 Prometheus 指标集合（每服务创建一个实例并传入 Metrics.Registry）。
type Metrics struct {
	calls    *prometheus.CounterVec
	state    *prometheus.GaugeVec
	duration *prometheus.HistogramVec
}

// NewMetrics 在注册表上注册 hq_resilience_* 指标；reg 为 nil 时返回 nil（测试/无指标模式）。
func NewMetrics(reg prometheus.Registerer) *Metrics {
	if reg == nil {
		return nil
	}
	m := &Metrics{
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "hq_resilience_calls_total",
			Help: "熔断器处理调用结果数（ok/error/timeout/canceled/rejected）",
		}, []string{"breaker", "outcome"}),
		state: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "hq_resilience_state",
			Help: "熔断器当前状态（0=closed, 1=half_open, 2=open）",
		}, []string{"breaker"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "hq_resilience_duration_seconds",
			Help:    "熔断器包装调用耗时（秒）",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}, []string{"breaker"}),
	}
	reg.MustRegister(m.calls, m.state, m.duration)
	return m
}

func (m *Metrics) init(name string) {
	if m != nil {
		m.state.WithLabelValues(name).Set(float64(StateClosed))
	}
}

func (m *Metrics) record(name, outcome string, d time.Duration) {
	if m == nil {
		return
	}
	m.calls.WithLabelValues(name, outcome).Inc()
	if outcome != "rejected" {
		m.duration.WithLabelValues(name).Observe(d.Seconds())
	}
}

func (m *Metrics) setState(name string, s State) {
	if m != nil {
		m.state.WithLabelValues(name).Set(float64(s))
	}
}

// Call 在超时上限内执行 fn；fn 应尊重传入的 context（网络调用均支持）。
// timeout<=0 时直接执行 fn。超时返回 ErrTimeout；父 context 取消返回父错误。
func Call(ctx context.Context, timeout time.Duration, fn func(context.Context) error) error {
	if fn == nil {
		return nil
	}
	if timeout <= 0 {
		return fn(ctx)
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("resilience panic: %v", r)
			}
		}()
		done <- fn(cctx)
	}()
	select {
	case err := <-done:
		if err == nil && cctx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			return ErrTimeout
		}
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return fmt.Errorf("%w: %v", ErrTimeout, err)
		}
		return err
	case <-cctx.Done():
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrTimeout
	}
}

// Breaker 线程安全熔断器。
type Breaker struct {
	name    string
	cfg     Config
	metrics *Metrics
	now     func() time.Time

	mu             sync.Mutex
	state          State
	failures       int
	openedAt       time.Time
	halfOpenFlight int
	halfOpenGen    uint64
}

// NewBreaker 创建熔断器。name 用于日志/指标标签；m 可为 nil。
func NewBreaker(name string, cfg Config, m *Metrics) *Breaker {
	return newBreakerWithClock(name, cfg, m, time.Now)
}

func newBreakerWithClock(name string, cfg Config, m *Metrics, now func() time.Time) *Breaker {
	if cfg.MaxFailures <= 0 {
		cfg.MaxFailures = 5
	}
	if cfg.OpenTimeout <= 0 {
		cfg.OpenTimeout = 10 * time.Second
	}
	if cfg.HalfOpenMax <= 0 {
		cfg.HalfOpenMax = 1
	}
	if now == nil {
		now = time.Now
	}
	b := &Breaker{name: name, cfg: cfg, metrics: m, now: now}
	m.init(name)
	return b
}

// Name 熔断器名称。
func (b *Breaker) Name() string { return b.name }

// Config 返回生效配置。
func (b *Breaker) Config() Config { return b.cfg }

// State 当前状态（同时处理 Open→HalfOpen 的时间推进，不修改探测计数）。
func (b *Breaker) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.advanceLocked()
	return b.state
}

// Failures 当前连续失败计数（测试/观测用）。
func (b *Breaker) Failures() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.failures
}

// Do 经熔断器与异步 goroutine 隔离超时包装执行 fn（兼容不尊重 ctx 的阻塞调用）。
// 返回 ErrOpen 表示被熔断快速拒绝；返回 ErrTimeout 表示超时失败。
func (b *Breaker) Do(ctx context.Context, fn func(context.Context) error) error {
	return b.do(ctx, false, fn)
}

// DoSync 经熔断器与同步 context.WithTimeout 快速路径执行 fn，不派生额外 goroutine 与缓冲通道；
// 适用于原生尊重 ctx 截止时间的下游调用（如 HTTP、SQL、Redis、Kafka）。
// 返回 ErrOpen 表示被熔断快速拒绝；返回 ErrTimeout 表示超时失败。
func (b *Breaker) DoSync(ctx context.Context, fn func(context.Context) error) error {
	return b.do(ctx, true, fn)
}

func (b *Breaker) do(ctx context.Context, syncPath bool, fn func(context.Context) error) error {
	start := b.now()
	var (
		enteredState State
		probeGen     uint64
	)
	b.mu.Lock()
	b.advanceLocked()
	enteredState = b.state
	switch b.state {
	case StateOpen:
		b.mu.Unlock()
		b.metrics.record(b.name, "rejected", 0)
		return ErrOpen
	case StateHalfOpen:
		if b.halfOpenFlight >= b.cfg.HalfOpenMax {
			b.mu.Unlock()
			b.metrics.record(b.name, "rejected", 0)
			return ErrOpen
		}
		b.halfOpenFlight++
		probeGen = b.halfOpenGen
	}
	b.mu.Unlock()

	var err error
	if syncPath {
		err = CallSync(ctx, b.cfg.Timeout, fn)
	} else {
		// timeout<=0 时 Call 直接执行 fn，panic 会向上传播；用 defer recover 兜底并转为错误，
		// 确保后续状态机能正确递减 halfOpenFlight、记录失败，不把熔断器永久锁死在半开态。
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("resilience panic: %v", r)
				}
			}()
			err = Call(ctx, b.cfg.Timeout, fn)
		}()
	}
	elapsed := b.now().Sub(start)

	// 调用方主动取消不视为依赖故障：仅归还同代半开探测名额、保持当前状态。
	if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		b.mu.Lock()
		if enteredState == StateHalfOpen && b.state == StateHalfOpen && b.halfOpenGen == probeGen && b.halfOpenFlight > 0 {
			b.halfOpenFlight--
		}
		b.mu.Unlock()
		outcome := "canceled"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			outcome = "timeout"
		}
		b.metrics.record(b.name, outcome, elapsed)
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if err == nil {
		switch enteredState {
		case StateHalfOpen:
			if b.state == StateHalfOpen && b.halfOpenGen == probeGen {
				b.failures = 0
				b.state = StateClosed
				b.halfOpenFlight = 0
				b.metrics.setState(b.name, b.state)
			}
		case StateClosed:
			if b.state == StateClosed {
				b.failures = 0
			}
		}
		b.metrics.record(b.name, "ok", elapsed)
		return nil
	}

	outcome := "error"
	if errors.Is(err, ErrTimeout) {
		outcome = "timeout"
	}
	switch enteredState {
	case StateHalfOpen:
		if b.state == StateHalfOpen && b.halfOpenGen == probeGen {
			if b.halfOpenFlight > 0 {
				b.halfOpenFlight--
			}
			b.tripLocked()
		}
	case StateClosed:
		if b.state == StateClosed {
			b.failures++
			if b.failures >= b.cfg.MaxFailures {
				b.tripLocked()
			}
		}
	}
	b.metrics.record(b.name, outcome, elapsed)
	return err
}

// advanceLocked 处理 Open 冷却到期后的半开迁移，并递增半开代次防止旧探测污染新周期。
func (b *Breaker) advanceLocked() {
	if b.state == StateOpen && b.now().Sub(b.openedAt) >= b.cfg.OpenTimeout {
		b.state = StateHalfOpen
		b.halfOpenFlight = 0
		b.halfOpenGen++
		b.metrics.setState(b.name, b.state)
	}
}

func (b *Breaker) tripLocked() {
	b.state = StateOpen
	b.openedAt = b.now()
	b.halfOpenFlight = 0
	b.metrics.setState(b.name, b.state)
}

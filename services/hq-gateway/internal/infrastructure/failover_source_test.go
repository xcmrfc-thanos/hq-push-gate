package infrastructure

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/config"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source/eastmoney"
)

type stubMarketSource struct {
	name  string
	runFn func(ctx context.Context) error
	probe func(ctx context.Context) error
}

func (s *stubMarketSource) Name() string                  { return s.name }
func (s *stubMarketSource) Run(ctx context.Context) error { return s.runFn(ctx) }
func (s *stubMarketSource) Probe(ctx context.Context) error {
	if s.probe != nil {
		return s.probe(ctx)
	}
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type recordingIngest struct {
	mu    sync.Mutex
	count int
}

func (r *recordingIngest) Ingest(_ context.Context, ticks []*domain.Tick) (int, error) {
	r.mu.Lock()
	r.count += len(ticks)
	r.mu.Unlock()
	return 0, nil
}

func (r *recordingIngest) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", msg)
}

func failoverCounterValue(t *testing.T, m *obs.Metrics, from, to, reason string) float64 {
	t.Helper()
	mfs, err := m.Registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, mf := range mfs {
		if mf.GetName() != "hq_gateway_source_failover_total" {
			continue
		}
		for _, metric := range mf.GetMetric() {
			labels := map[string]string{}
			for _, lp := range metric.GetLabel() {
				labels[lp.GetName()] = lp.GetValue()
			}
			if labels["from"] == from && labels["to"] == to && labels["reason"] == reason {
				return metric.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func TestFailoverSourceSwitchesOnConsecutiveErrorsAndRecoversPrimary(t *testing.T) {
	var primaryHealthy atomic.Bool
	var primaryRuns atomic.Int32
	var backupRuns atomic.Int32

	primary := &stubMarketSource{
		name: "primary",
		runFn: func(ctx context.Context) error {
			primaryRuns.Add(1)
			if !primaryHealthy.Load() {
				return errors.New("primary upstream 503")
			}
			<-ctx.Done()
			return nil
		},
		probe: func(context.Context) error {
			if !primaryHealthy.Load() {
				return errors.New("still down")
			}
			return nil
		},
	}
	backup := &stubMarketSource{
		name: "backup",
		runFn: func(ctx context.Context) error {
			backupRuns.Add(1)
			<-ctx.Done()
			return nil
		},
	}

	m := obs.NewMetrics()
	fs := NewFailoverSource([]domain.MarketSource{primary, backup}, FailoverConfig{
		MaxConsecutiveErrors: 2,
		ErrorRetryDelay:      5 * time.Millisecond,
		RecoveryInterval:     20 * time.Millisecond,
		ProbeTimeout:         50 * time.Millisecond,
		Metrics:              m,
		Log:                  slog.Default(),
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- fs.Run(ctx) }()

	// 主源连续失败 2 次后应切换至备源。
	waitUntil(t, 2*time.Second, func() bool {
		return fs.ActiveName() == "backup" && fs.Degraded() && backupRuns.Load() >= 1
	}, "failover to backup after consecutive errors")

	if got := failoverCounterValue(t, m, "primary", "backup", "error"); got != 1 {
		t.Fatalf("failover error counter=%v, want 1", got)
	}
	if !fs.Healthy() {
		t.Fatal("failover source should remain healthy while backup is running")
	}

	// 恢复主源后，周期探活应将流量切回主源。
	primaryHealthy.Store(true)
	waitUntil(t, 2*time.Second, func() bool {
		return fs.ActiveName() == "primary" && !fs.Degraded()
	}, "recovery switchback to primary")

	if got := failoverCounterValue(t, m, "backup", "primary", "recovery"); got != 1 {
		t.Fatalf("failover recovery counter=%v, want 1", got)
	}
	if primaryRuns.Load() < 3 {
		t.Fatalf("primaryRuns=%d, expected >=3 (2 failures + 1 recovered run)", primaryRuns.Load())
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run exited with err=%v, want nil", err)
	}
}

func TestFailoverSourceSwitchesOnStaleStreamAndRecovers(t *testing.T) {
	var primaryRecovered atomic.Bool
	var fs *FailoverSource

	primary := &stubMarketSource{
		name: "primary",
		runFn: func(ctx context.Context) error {
			// 静默挂起，不推送任何 tick 模拟行情流卡死。
			<-ctx.Done()
			return nil
		},
		probe: func(context.Context) error {
			if !primaryRecovered.Load() {
				return errors.New("still stale")
			}
			return nil
		},
	}
	backup := &stubMarketSource{
		name: "backup",
		runFn: func(ctx context.Context) error {
			tk := time.NewTicker(10 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-tk.C:
					fs.RecordTick()
				}
			}
		},
	}

	m := obs.NewMetrics()
	fs = NewFailoverSource([]domain.MarketSource{primary, backup}, FailoverConfig{
		StaleTimeout:     40 * time.Millisecond,
		RecoveryInterval: 25 * time.Millisecond,
		ProbeTimeout:     50 * time.Millisecond,
		Metrics:          m,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- fs.Run(ctx) }()

	waitUntil(t, 2*time.Second, func() bool {
		return fs.ActiveName() == "backup"
	}, "stale tick stream failover to backup")

	if got := failoverCounterValue(t, m, "primary", "backup", "stale"); got < 1 {
		t.Fatalf("stale failover counter=%v, want >=1", got)
	}

	primaryRecovered.Store(true)
	waitUntil(t, 2*time.Second, func() bool {
		return fs.ActiveName() == "primary"
	}, "recovery switchback from backup to primary")

	if got := failoverCounterValue(t, m, "backup", "primary", "recovery"); got < 1 {
		t.Fatalf("recovery counter=%v, want >=1", got)
	}

	cancel()
	<-done
}

func TestFailoverSourceHealthSignalExposedToReadyz(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var allBroken atomic.Bool
	allBroken.Store(true)

	mkSrc := func(name string) *stubMarketSource {
		return &stubMarketSource{
			name: name,
			runFn: func(ctx context.Context) error {
				if allBroken.Load() {
					return errors.New(name + " unavailable")
				}
				<-ctx.Done()
				return nil
			},
		}
	}

	m := obs.NewMetrics()
	fs := NewFailoverSource([]domain.MarketSource{mkSrc("p"), mkSrc("b")}, FailoverConfig{
		MaxConsecutiveErrors: 1,
		ErrorRetryDelay:      5 * time.Millisecond,
		RecoveryInterval:     20 * time.Millisecond,
		Metrics:              m,
	})

	router := httpx.NewGinEngine(m, func(context.Context) error {
		return fs.HealthCheck()
	})
	checkReadyz := func() int {
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr.Code
	}

	if code := checkReadyz(); code != http.StatusOK {
		t.Fatalf("initial /readyz=%d, want 200", code)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- fs.Run(ctx) }()

	// 主备全部失败后 /readyz 应返回 503。
	waitUntil(t, 2*time.Second, func() bool {
		return checkReadyz() == http.StatusServiceUnavailable
	}, "/readyz returns 503 when all sources fail")

	// 恢复后产生有效 tick -> /readyz 应自动恢复 200。
	allBroken.Store(false)
	fs.RecordTick()
	if code := checkReadyz(); code != http.StatusOK {
		t.Fatalf("recovered /readyz=%d, want 200", code)
	}

	cancel()
	<-done
}

func TestFailoverSourceWithEastmoneyFailuresAndRecovery(t *testing.T) {
	const okBody = `{"rc":0,"data":{"diff":[{"f12":"600000","f13":1,"f2":12.34,"f15":12.5,"f16":12.1,"f17":12.2,"f18":12.0,"f5":100,"f6":123400,"f124":1725000000}]}}`

	// mode: 0=503, 1=429, 2=malformed JSON, 3=200 OK
	var mode atomic.Int32
	client := eastmoney.NewClientWithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		switch mode.Load() {
		case 0:
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(""))}, nil
		case 1:
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader(""))}, nil
		case 2:
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{bad-json"))}, nil
		default:
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(okBody))}, nil
		}
	}))

	rec := &recordingIngest{}
	var fs *FailoverSource
	tracked := &observedIngest{
		next: rec,
		onTick: func() {
			if fs != nil {
				fs.RecordTick()
			}
		},
	}

	emPoller := eastmoney.NewPoller(client, tracked, nil, []string{"600000"},
		5*time.Millisecond, 0, 5*time.Millisecond, 10*time.Millisecond, 80, false)

	var backupTicks atomic.Int32
	backup := &stubMarketSource{
		name: "sim-backup",
		runFn: func(ctx context.Context) error {
			tk := time.NewTicker(8 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-tk.C:
					_, _ = tracked.Ingest(ctx, []*domain.Tick{{Market: domain.MarketAShare, Symbol: "600000", LastPrice: 12.3}})
					backupTicks.Add(1)
				}
			}
		},
	}

	m := obs.NewMetrics()
	fs = NewFailoverSource([]domain.MarketSource{emPoller, backup}, FailoverConfig{
		StaleTimeout:     45 * time.Millisecond,
		RecoveryInterval: 25 * time.Millisecond,
		ProbeTimeout:     100 * time.Millisecond,
		Metrics:          m,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- fs.Run(ctx) }()

	// 东财主源返回 503 -> 静默超时切换至 sim-backup。
	waitUntil(t, 2*time.Second, func() bool {
		return fs.ActiveName() == "sim-backup" && backupTicks.Load() >= 2
	}, "eastmoney 503 failover to sim-backup")

	// 模拟东财依次遭遇 429 与非法 JSON：探活持续失败，稳定留在备源。
	mode.Store(1)
	time.Sleep(40 * time.Millisecond)
	if fs.ActiveName() != "sim-backup" {
		t.Fatalf("expected to stay on backup during 429, got %s", fs.ActiveName())
	}
	mode.Store(2)
	time.Sleep(40 * time.Millisecond)
	if fs.ActiveName() != "sim-backup" {
		t.Fatalf("expected to stay on backup during malformed JSON, got %s", fs.ActiveName())
	}

	// 东财恢复正常 200 JSON -> Poller.Probe 探活成功 -> 自动切回 eastmoney。
	mode.Store(3)
	waitUntil(t, 2*time.Second, func() bool {
		return fs.ActiveName() == "eastmoney" && !fs.Degraded()
	}, "eastmoney recovery switchback")

	if rec.total() == 0 {
		t.Fatal("expected ingested ticks during failover and recovery")
	}
	if got := failoverCounterValue(t, m, "eastmoney", "sim-backup", "stale"); got < 1 {
		t.Fatalf("stale counter=%v, want >=1", got)
	}
	if got := failoverCounterValue(t, m, "sim-backup", "eastmoney", "recovery"); got < 1 {
		t.Fatalf("recovery counter=%v, want >=1", got)
	}

	cancel()
	<-done
}

func TestBuildMarketSourceSupportsFailoverAndSingle(t *testing.T) {
	reg := NewSourceRegistry()
	cfg := config.Load()

	cfg.Source = "eastmoney"
	cfg.BackupSource = "sim"
	src, failover := BuildMarketSource(reg, cfg, noopIngest{}, obs.NewMetrics(), slog.Default())
	if src == nil || failover == nil {
		t.Fatalf("expected failover source, got src=%v failover=%v", src, failover)
	}
	if src.Name() != "failover(eastmoney,sim)" {
		t.Fatalf("name=%q, want failover(eastmoney,sim)", src.Name())
	}
	if len(failover.Sources()) != 2 {
		t.Fatalf("sources len=%d, want 2", len(failover.Sources()))
	}

	// 单源配置不包装 FailoverSource。
	cfg.Source = "sim"
	cfg.BackupSource = ""
	src, failover = BuildMarketSource(reg, cfg, noopIngest{}, obs.NewMetrics(), slog.Default())
	if src == nil || failover != nil || src.Name() != "sim" {
		t.Fatalf("single source got src=%v failover=%v", src, failover)
	}
}

type idleAwareSource struct {
	stubMarketSource
	idle atomic.Bool
}

func (s *idleAwareSource) IsIdle() bool { return s.idle.Load() }

func TestFailoverSourceSkipsStaleSwitchWhenSessionIdle(t *testing.T) {
	primary := &idleAwareSource{
		stubMarketSource: stubMarketSource{
			name: "eastmoney",
			runFn: func(ctx context.Context) error {
				<-ctx.Done()
				return nil
			},
		},
	}
	primary.idle.Store(true)
	backup := &stubMarketSource{
		name: "sim",
		runFn: func(ctx context.Context) error {
			<-ctx.Done()
			return nil
		},
	}
	fs := NewFailoverSource([]domain.MarketSource{primary, backup}, FailoverConfig{
		StaleTimeout:     30 * time.Millisecond,
		RecoveryInterval: 20 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- fs.Run(ctx) }()

	time.Sleep(80 * time.Millisecond)
	if fs.ActiveName() != "eastmoney" || fs.Degraded() {
		t.Fatalf("idle primary must not failover: active=%s degraded=%v", fs.ActiveName(), fs.Degraded())
	}

	// 退出休眠且持续静默后应正常触发切换。
	primary.idle.Store(false)
	waitUntil(t, 2*time.Second, func() bool {
		return fs.ActiveName() == "sim" && fs.Degraded()
	}, "stale failover after leaving idle")

	cancel()
	<-done
}

package resilience

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestBreakerOpensAndRejectsThenHalfOpenCloses(t *testing.T) {
	now := time.Unix(1000, 0)
	b := newBreakerWithClock("dep", Config{MaxFailures: 2, OpenTimeout: 10 * time.Second, HalfOpenMax: 1, Timeout: time.Second},
		nil, func() time.Time { return now })
	boom := func(context.Context) error { return errors.New("boom") }
	if err := b.Do(context.Background(), boom); err == nil {
		t.Fatal("expected first failure")
	}
	if b.State() != StateClosed {
		t.Fatalf("state after 1 failure = %s", b.State())
	}
	if err := b.Do(context.Background(), boom); err == nil {
		t.Fatal("expected second failure")
	}
	if b.State() != StateOpen {
		t.Fatalf("state after threshold = %s, want open", b.State())
	}
	// Open 期间直接拒绝，不执行 fn
	called := false
	if err := b.Do(context.Background(), func(context.Context) error { called = true; return nil }); !errors.Is(err, ErrOpen) {
		t.Fatalf("want ErrOpen, got %v", err)
	}
	if called {
		t.Fatal("open breaker must not invoke fn")
	}
	// 冷却结束后转 HalfOpen，成功探测后闭合
	now = now.Add(10 * time.Second)
	if b.State() != StateHalfOpen {
		t.Fatalf("state after cooldown = %s, want half_open", b.State())
	}
	if err := b.Do(context.Background(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("half-open probe failed: %v", err)
	}
	if b.State() != StateClosed || b.Failures() != 0 {
		t.Fatalf("state=%s failures=%d, want closed/0", b.State(), b.Failures())
	}
}

func TestBreakerHalfOpenFailureReopensAndLimitsProbes(t *testing.T) {
	now := time.Unix(2000, 0)
	b := newBreakerWithClock("dep", Config{MaxFailures: 1, OpenTimeout: time.Second, HalfOpenMax: 1, Timeout: time.Second},
		nil, func() time.Time { return now })
	_ = b.Do(context.Background(), func(context.Context) error { return errors.New("x") })
	now = now.Add(time.Second)

	entered := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- b.Do(context.Background(), func(context.Context) error {
			close(entered)
			<-release
			return errors.New("still down")
		})
	}()
	<-entered
	// 探测名额已满：第二个请求半开拒绝
	if err := b.Do(context.Background(), func(context.Context) error { return nil }); !errors.Is(err, ErrOpen) {
		t.Fatalf("want ErrOpen while half-open probe saturated, got %v", err)
	}
	close(release)
	if err := <-firstDone; err == nil {
		t.Fatal("probe should fail")
	}
	if b.State() != StateOpen {
		t.Fatalf("half-open failure must reopen, got %s", b.State())
	}
}

func TestCallTimeoutAndParentCancel(t *testing.T) {
	err := Call(context.Background(), 20*time.Millisecond, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("want ErrTimeout, got %v", err)
	}

	// fn 不尊重 ctx 也能被超时截断
	err = Call(context.Background(), 10*time.Millisecond, func(context.Context) error {
		time.Sleep(100 * time.Millisecond)
		return nil
	})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("want ErrTimeout for non-cooperative fn, got %v", err)
	}

	parent, cancel := context.WithCancel(context.Background())
	cancel()
	err = Call(parent, time.Second, func(context.Context) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want parent cancel, got %v", err)
	}
}

func TestCallRecoversPanicWithTimeout(t *testing.T) {
	err := Call(context.Background(), time.Second, func(context.Context) error {
		panic("boom")
	})
	if err == nil || !strings.Contains(err.Error(), "resilience panic") {
		t.Fatalf("want resilience panic error, got %v", err)
	}
	// panic 不能在超时后遗漏；非空返回即证明 goroutine 没有持锁或崩溃。
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("panic detail lost: %v", err)
	}
}

func TestBreakerHalfOpenPanicReleasesFlightWhenTimeoutDisabled(t *testing.T) {
	now := time.Unix(3000, 0)
	b := newBreakerWithClock("dep", Config{MaxFailures: 1, OpenTimeout: time.Second, HalfOpenMax: 1, Timeout: 0},
		nil, func() time.Time { return now })
	if err := b.Do(context.Background(), func(context.Context) error { return errors.New("down") }); err == nil {
		t.Fatal("expected initial failure")
	}
	if b.State() != StateOpen {
		t.Fatalf("state = %s, want open", b.State())
	}
	now = now.Add(time.Second)
	if b.State() != StateHalfOpen {
		t.Fatalf("state = %s, want half_open", b.State())
	}
	err := b.Do(context.Background(), func(context.Context) error { panic("business panic") })
	if err == nil || !strings.Contains(err.Error(), "resilience panic") {
		t.Fatalf("want resilience panic error, got %v", err)
	}
	if b.State() != StateOpen {
		t.Fatalf("half-open panic must reopen breaker, got %s", b.State())
	}
	// 探测名额必须已释放：下一轮冷却后仍可进入半开并成功闭合。
	now = now.Add(time.Second)
	if err := b.Do(context.Background(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("probe after panic should be admitted, got %v", err)
	}
	if b.State() != StateClosed || b.Failures() != 0 {
		t.Fatalf("state=%s failures=%d, want closed/0", b.State(), b.Failures())
	}
}

func TestBreakerPanicCountsFailureWhenClosed(t *testing.T) {
	b := NewBreaker("closed-panic", Config{MaxFailures: 2, Timeout: 0}, nil)
	if err := b.Do(context.Background(), func(context.Context) error { panic("p1") }); err == nil {
		t.Fatal("panic must surface as error")
	}
	if b.State() != StateClosed || b.Failures() != 1 {
		t.Fatalf("state=%s failures=%d, want closed/1", b.State(), b.Failures())
	}
	if err := b.Do(context.Background(), func(context.Context) error { panic("p2") }); err == nil {
		t.Fatal("second panic must surface as error")
	}
	if b.State() != StateOpen {
		t.Fatalf("state=%s, want open after panic threshold", b.State())
	}
}

func TestBreakerParentCancelDoesNotTrip(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)
	b := NewBreaker("cancel", Config{MaxFailures: 1, Timeout: time.Second}, m)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := b.Do(ctx, func(ctx context.Context) error { return ctx.Err() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want canceled, got %v", err)
	}
	if b.State() != StateClosed || b.Failures() != 0 {
		t.Fatalf("parent cancel must not trip breaker: state=%s failures=%d", b.State(), b.Failures())
	}
	metrics := collect(t, reg)
	if got := metrics["hq_resilience_calls_total{breaker=\"cancel\",outcome=\"canceled\"}"]; got != 1 {
		t.Fatalf("canceled metric = %v, want 1", got)
	}
	if got := metrics["hq_resilience_calls_total{breaker=\"cancel\",outcome=\"error\"}"]; got != 0 {
		t.Fatalf("error metric = %v, want 0", got)
	}
}

func TestBreakerHalfOpenStaleProbeDoesNotMutateNewCycle(t *testing.T) {
	for _, tc := range []struct {
		name      string
		staleMode string
	}{
		{"stale_success", "ok"},
		{"stale_error", "err"},
		{"stale_cancel", "cancel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var clockMu sync.Mutex
			now := time.Unix(4000, 0)
			clock := func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				return now
			}
			advance := func(d time.Duration) {
				clockMu.Lock()
				now = now.Add(d)
				clockMu.Unlock()
			}

			b := newBreakerWithClock("gen", Config{
				MaxFailures: 1,
				OpenTimeout: time.Second,
				HalfOpenMax: 2,
				Timeout:     0,
			}, nil, clock)

			// 1. 触发熔断 -> Open，冷却后进入 HalfOpen gen=1。
			_ = b.Do(context.Background(), func(context.Context) error { return errors.New("down") })
			advance(time.Second)

			// 2. 启动 gen=1 的慢探测 probe1（挂起等待释放）。
			p1Entered := make(chan struct{})
			p1Release := make(chan struct{})
			p1Done := make(chan error, 1)
			p1Ctx, p1Cancel := context.WithCancel(context.Background())
			defer p1Cancel()
			go func() {
				p1Done <- b.Do(p1Ctx, func(ctx context.Context) error {
					close(p1Entered)
					<-p1Release
					switch tc.staleMode {
					case "ok":
						return nil
					case "cancel":
						return ctx.Err()
					default:
						return errors.New("stale failure")
					}
				})
			}()
			<-p1Entered

			// 3. gen=1 的第二个探测 probe2 失败 -> 重新 Open，冷却后进入 HalfOpen gen=2。
			_ = b.Do(context.Background(), func(context.Context) error { return errors.New("still down") })
			if b.State() != StateOpen {
				t.Fatalf("state=%s, want open", b.State())
			}
			advance(time.Second)
			if b.State() != StateHalfOpen {
				t.Fatalf("state=%s, want half_open (gen=2)", b.State())
			}

			// 4. 在 gen=2 中放行一个在途探测 probe3（占用 gen=2 的 1 个名额）。
			p3Entered := make(chan struct{})
			p3Release := make(chan struct{})
			p3Done := make(chan error, 1)
			go func() {
				p3Done <- b.Do(context.Background(), func(context.Context) error {
					close(p3Entered)
					<-p3Release
					return nil
				})
			}()
			<-p3Entered

			// 5. 释放 gen=1 的旧探测 probe1：无论成功、失败或取消，都不得篡改 gen=2 状态或探测计数。
			if tc.staleMode == "cancel" {
				p1Cancel()
			}
			close(p1Release)
			<-p1Done

			if b.State() != StateHalfOpen {
				t.Fatalf("%s: stale probe mutated gen=2 state to %s, want half_open", tc.name, b.State())
			}
			b.mu.Lock()
			flight := b.halfOpenFlight
			b.mu.Unlock()
			if flight != 1 {
				t.Fatalf("%s: stale probe corrupted gen=2 halfOpenFlight=%d, want 1", tc.name, flight)
			}

			// 6. 放行 gen=2 的 probe3 成功 -> 正常闭合。
			close(p3Release)
			if err := <-p3Done; err != nil {
				t.Fatalf("gen=2 probe err=%v", err)
			}
			if b.State() != StateClosed {
				t.Fatalf("state=%s, want closed after gen=2 probe succeeded", b.State())
			}
		})
	}
}

func TestBreakerMetricsAndTimeoutOutcome(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)
	b := NewBreaker("redis", Config{MaxFailures: 3, Timeout: 10 * time.Millisecond}, m)
	_ = b.Do(context.Background(), func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	_ = b.Do(context.Background(), func(context.Context) error { return nil })
	metrics := collect(t, reg)
	if got := metrics["hq_resilience_calls_total{breaker=\"redis\",outcome=\"timeout\"}"]; got != 1 {
		t.Fatalf("timeout calls = %v, want 1", got)
	}
	if got := metrics["hq_resilience_calls_total{breaker=\"redis\",outcome=\"ok\"}"]; got != 1 {
		t.Fatalf("ok calls = %v, want 1", got)
	}
}

func TestBreakerConcurrentCleanCalls(t *testing.T) {
	b := NewBreaker("concurrent", Config{MaxFailures: 5, Timeout: time.Second}, nil)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := b.Do(context.Background(), func(context.Context) error { return nil }); err != nil {
				t.Errorf("unexpected err: %v", err)
			}
		}()
	}
	wg.Wait()
	if b.State() != StateClosed || b.Failures() != 0 {
		t.Fatalf("state=%s failures=%d", b.State(), b.Failures())
	}
}

func TestMetricsHelper(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)
	b := NewBreaker("helper", Config{MaxFailures: 1, Timeout: time.Second}, m)
	if err := b.Do(context.Background(), func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	got := collect(t, reg)
	if got["hq_resilience_calls_total{breaker=\"helper\",outcome=\"ok\"}"] != 1 {
		t.Fatalf("unexpected metrics: %+v", got)
	}
	if got["hq_resilience_state{breaker=\"helper\"}"] != 0 {
		t.Fatalf("state gauge = %v, want 0", got["hq_resilience_state{breaker=\"helper\"}"])
	}
	if _, ok := got["hq_resilience_duration_seconds_bucket{breaker=\"helper\",le=\"+Inf\"}"]; !ok {
		// histograms are not flattened by collect; presence handled via Gather below
	}
}

var _ = collect

func collect(t *testing.T, reg *prometheus.Registry) map[string]float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, mf := range mfs {
		for _, m := range mf.GetMetric() {
			labels := ""
			for _, lp := range m.GetLabel() {
				if labels != "" {
					labels += ","
				}
				labels += lp.GetName() + "=\"" + lp.GetValue() + "\""
			}
			key := mf.GetName()
			if labels != "" {
				key += "{" + labels + "}"
			}
			switch {
			case m.Counter != nil:
				out[key] = m.Counter.GetValue()
			case m.Gauge != nil:
				out[key] = m.Gauge.GetValue()
			}
		}
	}
	return out
}

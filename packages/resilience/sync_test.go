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

func TestCallSyncTimeoutCancelAndPanic(t *testing.T) {
	t.Run("nil fn returns nil", func(t *testing.T) {
		if err := CallSync(context.Background(), time.Second, nil); err != nil {
			t.Fatalf("CallSync(nil)=%v, want nil", err)
		}
	})

	t.Run("timeout returns ErrTimeout", func(t *testing.T) {
		err := CallSync(context.Background(), 15*time.Millisecond, func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("want ErrTimeout, got %v", err)
		}
	})

	t.Run("nil return after deadline exceeded returns ErrTimeout", func(t *testing.T) {
		err := CallSync(context.Background(), 10*time.Millisecond, func(ctx context.Context) error {
			<-ctx.Done()
			return nil
		})
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("want ErrTimeout when cctx expired, got %v", err)
		}
	})

	t.Run("parent cancel returns context.Canceled without invoking fn", func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		cancel()
		called := false
		err := CallSync(parent, time.Second, func(context.Context) error {
			called = true
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
		if called {
			t.Fatal("already-canceled parent ctx should fast-fail without calling fn")
		}
	})

	t.Run("recovers panic with and without timeout", func(t *testing.T) {
		for _, timeout := range []time.Duration{0, time.Second} {
			err := CallSync(context.Background(), timeout, func(context.Context) error {
				panic("sync boom")
			})
			if err == nil || !strings.Contains(err.Error(), "resilience panic") || !strings.Contains(err.Error(), "sync boom") {
				t.Fatalf("timeout=%v: want resilience panic, got %v", timeout, err)
			}
		}
	})
}

func TestExecutorDoSyncAndDoValueSync(t *testing.T) {
	t.Run("nil executor runs directly", func(t *testing.T) {
		var exec *Executor
		got, err := DoValueSync(context.Background(), exec, func(context.Context) (int, error) {
			return 99, nil
		})
		if err != nil || got != 99 {
			t.Fatalf("got=(%d,%v), want (99,nil)", got, err)
		}
	})

	t.Run("timeout only without breaker", func(t *testing.T) {
		exec := NewExecutor(15*time.Millisecond, nil)
		got, err := DoValueSync(context.Background(), exec, func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "late", ctx.Err()
		})
		if !errors.Is(err, ErrTimeout) || got != "" {
			t.Fatalf("got=(%q,%v), want (\"\", ErrTimeout)", got, err)
		}
	})

	t.Run("parent cancel records canceled outcome and does not trip breaker", func(t *testing.T) {
		reg := prometheus.NewRegistry()
		m := NewMetrics(reg)
		b := NewBreaker("sync-cancel", Config{MaxFailures: 1, Timeout: time.Second}, m)
		exec := NewExecutor(500*time.Millisecond, b)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := exec.DoSync(ctx, func(cctx context.Context) error { return cctx.Err() })
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err=%v, want context.Canceled", err)
		}
		if b.State() != StateClosed || b.Failures() != 0 {
			t.Fatalf("cancel tripped breaker: state=%s failures=%d", b.State(), b.Failures())
		}
		got := collect(t, reg)
		if got["hq_resilience_calls_total{breaker=\"sync-cancel\",outcome=\"canceled\"}"] != 1 {
			t.Fatalf("canceled outcome=%v, want 1", got)
		}
	})

	t.Run("breaker timeout trips open then recovers via half-open", func(t *testing.T) {
		reg := prometheus.NewRegistry()
		m := NewMetrics(reg)
		var clockMu sync.Mutex
		now := time.Unix(5000, 0)
		clock := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}

		b := newBreakerWithClock("sync-dep", Config{
			MaxFailures: 2,
			OpenTimeout: 5 * time.Second,
			HalfOpenMax: 1,
			Timeout:     15 * time.Millisecond,
		}, m, clock)
		exec := NewExecutor(0, b)

		// 两次超时后熔断器转 Open。
		for i := 0; i < 2; i++ {
			err := exec.DoSync(context.Background(), func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			})
			if !errors.Is(err, ErrTimeout) {
				t.Fatalf("call %d err=%v, want ErrTimeout", i, err)
			}
		}
		if b.State() != StateOpen {
			t.Fatalf("state=%s, want open", b.State())
		}

		// Open 态快速拒绝。
		called := false
		val, err := DoValueSync(context.Background(), exec, func(context.Context) (int, error) {
			called = true
			return 1, nil
		})
		if !errors.Is(err, ErrOpen) || val != 0 || called {
			t.Fatalf("want fast reject ErrOpen, got val=%d err=%v called=%v", val, err, called)
		}

		// 冷却期满后 HalfOpen 探测成功闭合。
		clockMu.Lock()
		now = now.Add(5 * time.Second)
		clockMu.Unlock()

		val, err = DoValueSync(context.Background(), exec, func(context.Context) (int, error) {
			return 7, nil
		})
		if err != nil || val != 7 {
			t.Fatalf("half-open probe got=(%d,%v), want (7,nil)", val, err)
		}
		if b.State() != StateClosed || b.Failures() != 0 {
			t.Fatalf("state=%s failures=%d, want closed/0", b.State(), b.Failures())
		}

		got := collect(t, reg)
		if got["hq_resilience_calls_total{breaker=\"sync-dep\",outcome=\"timeout\"}"] != 2 {
			t.Fatalf("timeout count=%v, want 2", got)
		}
		if got["hq_resilience_calls_total{breaker=\"sync-dep\",outcome=\"rejected\"}"] != 1 {
			t.Fatalf("rejected count=%v, want 1", got)
		}
		if got["hq_resilience_calls_total{breaker=\"sync-dep\",outcome=\"ok\"}"] != 1 {
			t.Fatalf("ok count=%v, want 1", got)
		}
	})
}

func TestBreakerDoSyncHalfOpenGenerationGuard(t *testing.T) {
	for _, tc := range []struct {
		name      string
		staleMode string
	}{
		{"stale_ok", "ok"},
		{"stale_err", "err"},
		{"stale_cancel", "cancel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var clockMu sync.Mutex
			now := time.Unix(6000, 0)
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

			b := newBreakerWithClock("sync-gen", Config{
				MaxFailures: 1,
				OpenTimeout: time.Second,
				HalfOpenMax: 2,
				Timeout:     time.Second,
			}, nil, clock)

			_ = b.DoSync(context.Background(), func(context.Context) error { return errors.New("down") })
			advance(time.Second)

			p1Entered := make(chan struct{})
			p1Release := make(chan struct{})
			p1Done := make(chan error, 1)
			p1Ctx, p1Cancel := context.WithCancel(context.Background())
			defer p1Cancel()
			go func() {
				p1Done <- b.DoSync(p1Ctx, func(ctx context.Context) error {
					close(p1Entered)
					<-p1Release
					switch tc.staleMode {
					case "ok":
						return nil
					case "cancel":
						return ctx.Err()
					default:
						return errors.New("stale fail")
					}
				})
			}()
			<-p1Entered

			// gen=1 第二个探测失败 -> 重开 -> 冷却后进入 gen=2。
			_ = b.DoSync(context.Background(), func(context.Context) error { return errors.New("still down") })
			advance(time.Second)
			if b.State() != StateHalfOpen {
				t.Fatalf("state=%s, want half_open", b.State())
			}

			p3Entered := make(chan struct{})
			p3Release := make(chan struct{})
			p3Done := make(chan error, 1)
			go func() {
				p3Done <- b.DoSync(context.Background(), func(context.Context) error {
					close(p3Entered)
					<-p3Release
					return nil
				})
			}()
			<-p3Entered

			// 释放 gen=1 过期探测，不得污染 gen=2 状态与在途计数。
			if tc.staleMode == "cancel" {
				p1Cancel()
			}
			close(p1Release)
			<-p1Done

			if b.State() != StateHalfOpen {
				t.Fatalf("%s: stale probe mutated state to %s, want half_open", tc.name, b.State())
			}
			b.mu.Lock()
			flight := b.halfOpenFlight
			b.mu.Unlock()
			if flight != 1 {
				t.Fatalf("%s: stale probe corrupted halfOpenFlight=%d, want 1", tc.name, flight)
			}

			close(p3Release)
			if err := <-p3Done; err != nil {
				t.Fatalf("gen=2 probe err=%v", err)
			}
			if b.State() != StateClosed {
				t.Fatalf("state=%s, want closed", b.State())
			}
		})
	}
}

func TestDoSyncConcurrentRace(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)
	b := NewBreaker("sync-race", Config{MaxFailures: 50, OpenTimeout: 50 * time.Millisecond, Timeout: time.Second}, m)
	exec := NewExecutor(0, b)

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if (id+i)%11 == 0 {
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					_ = exec.DoSync(ctx, func(cctx context.Context) error { return cctx.Err() })
					continue
				}
				v, err := DoValueSync(context.Background(), exec, func(context.Context) (int, error) {
					return id + i, nil
				})
				if err != nil || v != id+i {
					t.Errorf("DoValueSync got=(%d,%v), want (%d,nil)", v, err, id+i)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestDoSyncAllocsLowerThanAsyncDo(t *testing.T) {
	ctx := context.Background()
	noop := func(context.Context) error { return nil }

	bZero := NewBreaker("alloc-zero", Config{MaxFailures: 5, Timeout: 0}, nil)
	zeroAllocs := testing.AllocsPerRun(200, func() {
		if err := bZero.DoSync(ctx, noop); err != nil {
			t.Fatal(err)
		}
	})
	if zeroAllocs != 0 {
		t.Fatalf("DoSync(timeout=0) allocs/op = %.1f, want 0", zeroAllocs)
	}

	syncAllocs := testing.AllocsPerRun(200, func() {
		if err := CallSync(ctx, time.Second, noop); err != nil {
			t.Fatal(err)
		}
	})
	asyncAllocs := testing.AllocsPerRun(200, func() {
		if err := Call(ctx, time.Second, noop); err != nil {
			t.Fatal(err)
		}
	})
	if syncAllocs >= asyncAllocs {
		t.Fatalf("expected CallSync allocs (%.1f) < Call allocs (%.1f)", syncAllocs, asyncAllocs)
	}
}

func BenchmarkCall(b *testing.B) {
	ctx := context.Background()
	noop := func(context.Context) error { return nil }
	b.ReportAllocs()
	for b.Loop() {
		_ = Call(ctx, time.Second, noop)
	}
}

func BenchmarkCallSync(b *testing.B) {
	ctx := context.Background()
	noop := func(context.Context) error { return nil }
	b.ReportAllocs()
	for b.Loop() {
		_ = CallSync(ctx, time.Second, noop)
	}
}

func BenchmarkExecutorDo(b *testing.B) {
	ctx := context.Background()
	exec := NewExecutor(0, NewBreaker("bench-async", Config{MaxFailures: 5, Timeout: time.Second}, nil))
	noop := func(context.Context) error { return nil }
	b.ReportAllocs()
	for b.Loop() {
		_ = exec.Do(ctx, noop)
	}
}

func BenchmarkExecutorDoSync(b *testing.B) {
	ctx := context.Background()
	exec := NewExecutor(0, NewBreaker("bench-sync", Config{MaxFailures: 5, Timeout: time.Second}, nil))
	noop := func(context.Context) error { return nil }
	b.ReportAllocs()
	for b.Loop() {
		_ = exec.DoSync(ctx, noop)
	}
}

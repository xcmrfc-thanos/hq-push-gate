package resilience

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestExecutorTimeoutAndBreaker(t *testing.T) {
	t.Run("nil executor runs fn directly", func(t *testing.T) {
		var exec *Executor
		got, err := DoValue(context.Background(), exec, func(context.Context) (int, error) {
			return 42, nil
		})
		if err != nil || got != 42 {
			t.Fatalf("got=(%d,%v), want (42,nil)", got, err)
		}
	})

	t.Run("timeout only without breaker", func(t *testing.T) {
		exec := NewExecutor(20*time.Millisecond, nil)
		got, err := DoValue(context.Background(), exec, func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "late", ctx.Err()
		})
		if !errors.Is(err, ErrTimeout) || got != "" {
			t.Fatalf("got=(%q,%v), want (\"\", ErrTimeout)", got, err)
		}
	})

	t.Run("breaker trips and short-circuits subsequent calls", func(t *testing.T) {
		b := NewBreaker("exec-dep", Config{MaxFailures: 2, OpenTimeout: time.Minute, Timeout: 0}, nil)
		exec := NewExecutor(50*time.Millisecond, b)
		boom := errors.New("downstream down")

		for i := 0; i < 2; i++ {
			if err := exec.Do(context.Background(), func(context.Context) error { return boom }); !errors.Is(err, boom) {
				t.Fatalf("call %d err=%v, want boom", i, err)
			}
		}

		called := false
		val, err := DoValue(context.Background(), exec, func(context.Context) (int, error) {
			called = true
			return 7, nil
		})
		if !errors.Is(err, ErrOpen) || val != 0 || called {
			t.Fatalf("expected fast reject ErrOpen, got val=%d err=%v called=%v", val, err, called)
		}
	})

	t.Run("DoValue race-free on non-cooperative timeout", func(t *testing.T) {
		exec := NewExecutor(10*time.Millisecond, nil)
		done := make(chan struct{})
		got, err := DoValue(context.Background(), exec, func(context.Context) (string, error) {
			defer close(done)
			time.Sleep(30 * time.Millisecond)
			return "delayed", nil
		})
		if !errors.Is(err, ErrTimeout) || got != "" {
			t.Fatalf("got=(%q,%v), want (\"\", ErrTimeout)", got, err)
		}
		<-done
	})
}

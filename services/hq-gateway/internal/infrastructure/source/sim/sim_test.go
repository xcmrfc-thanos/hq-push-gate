package sim

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

type recBatch struct {
	ctxTrace string
	ticks    []*domain.Tick
}

type recIngest struct {
	mu      sync.Mutex
	batches []recBatch
}

func (r *recIngest) Ingest(ctx context.Context, ticks []*domain.Tick) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := append([]*domain.Tick(nil), ticks...)
	r.batches = append(r.batches, recBatch{ctxTrace: obs.TraceFromCtx(ctx), ticks: cp})
	return 0, nil
}

func (r *recIngest) snapshot() []recBatch {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]recBatch, len(r.batches))
	copy(out, r.batches)
	return out
}

func runTicker(t *testing.T, count int, rate float64, batch int, d time.Duration) []recBatch {
	t.Helper()
	rec := &recIngest{}
	tk := NewTicker(rec, nil, count, rate, batch)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan any, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- r
				return
			}
			done <- nil
		}()
		_ = tk.Run(ctx)
	}()
	time.Sleep(d)
	cancel()
	select {
	case v := <-done:
		if v != nil {
			t.Fatalf("Run panicked: %v", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after context cancel")
	}
	return rec.snapshot()
}

func TestRunRateZeroPausesEmitting(t *testing.T) {
	batches := runTicker(t, 8, 0, 2, 350*time.Millisecond)
	if len(batches) != 0 {
		t.Fatalf("rate=0 should emit nothing, got %d batches", len(batches))
	}
}

func TestRunRateBelowTenThrottlesProportionally(t *testing.T) {
	batches := runTicker(t, 8, 5, 1, 1050*time.Millisecond)
	if len(batches) < 3 || len(batches) > 8 {
		t.Fatalf("rate=5 over ~1s emitted %d batches, want proportional ~5 (3..8)", len(batches))
	}
	for _, b := range batches {
		if len(b.ticks) != 1 {
			t.Fatalf("batch size=%d want 1", len(b.ticks))
		}
	}
}

func TestRunNonPositiveCountNoPanic(t *testing.T) {
	for _, count := range []int{0, -3} {
		batches := runTicker(t, count, 50, 2, 250*time.Millisecond)
		if len(batches) != 0 {
			t.Fatalf("count=%d should emit nothing, got %d batches", count, len(batches))
		}
	}
}

func TestRunAssignsTraceIDPerBatch(t *testing.T) {
	batches := runTicker(t, 4, 5, 2, 750*time.Millisecond)
	if len(batches) == 0 {
		t.Fatal("expected at least one batch")
	}
	seen := map[string]bool{}
	for i, b := range batches {
		if b.ctxTrace == "" {
			t.Fatalf("batch %d ctx trace empty", i)
		}
		seen[b.ctxTrace] = true
		if len(b.ticks) == 0 {
			t.Fatalf("batch %d has no ticks", i)
		}
		for j, tk := range b.ticks {
			if tk.TraceId == "" {
				t.Fatalf("batch %d tick %d TraceId empty", i, j)
			}
			if tk.TraceId != b.ctxTrace {
				t.Fatalf("batch %d tick %d TraceId=%q want ctx trace=%q", i, j, tk.TraceId, b.ctxTrace)
			}
		}
	}
	if len(seen) < 2 {
		t.Fatalf("expected distinct trace per batch, got %v", seen)
	}
}

func TestRunShutdownReturnsNilOnCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tk := NewTicker(&recIngest{}, nil, 4, 5, 2)
	if err := tk.Run(ctx); err != nil {
		t.Fatalf("Run on canceled ctx returned err=%v, want nil", err)
	}
}

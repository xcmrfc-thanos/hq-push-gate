package eastmoney

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

type fakeIngest struct {
	mu    sync.Mutex
	ticks []*domain.Tick
	done  chan struct{}
	need  int
}

func newFakeIngest(need int) *fakeIngest {
	return &fakeIngest{done: make(chan struct{}), need: need}
}

func (f *fakeIngest) Ingest(_ context.Context, ticks []*domain.Tick) (int, error) {
	f.mu.Lock()
	f.ticks = append(f.ticks, ticks...)
	reached := len(f.ticks) >= f.need
	f.mu.Unlock()
	if reached {
		select {
		case <-f.done:
		default:
			close(f.done)
		}
	}
	return 0, nil
}

func (f *fakeIngest) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.ticks)
}

const oneTick = `{"data":{"diff":[{"f12":"600000","f13":1,"f2":12.34,"f15":12.5,"f16":12.1,"f17":12.2,"f18":12.0,"f5":1,"f6":1,"f124":1725000000}]}}`

func failingThenOK(failN *int) rtFunc {
	return func(*http.Request) (*http.Response, error) {
		if *failN > 0 {
			*failN--
			return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return respJSON(oneTick)
	}
}

func TestPollerRecoversAfterFailures(t *testing.T) {
	failN := 3
	ingest := newFakeIngest(1)
	c := newClientWith(failingThenOK(&failN))

	p := NewPoller(c, ingest, slog.Default(), []string{"600000"},
		time.Millisecond, 0, time.Millisecond, 5*time.Millisecond, 80, false)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = p.Run(ctx) }()

	select {
	case <-ingest.done:
		if failN != 0 {
			t.Errorf("remaining failures = %d, want 0", failN)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("recovery failed, got %d ticks", ingest.total())
	}
}

func TestPollerStopsOnContextCancel(t *testing.T) {
	ingest := newFakeIngest(1 << 30)
	c := newClientWith(failingThenOK(new(int)))
	p := NewPoller(c, ingest, nil, []string{"600000"}, time.Millisecond, 0, time.Millisecond, time.Millisecond, 80, false)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("want nil on cancel, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit after cancel")
	}
}

func TestBackoffCurve(t *testing.T) {
	fn := backoffFn(time.Second, 5*time.Minute)
	lower := map[int]time.Duration{
		1:  time.Second,
		2:  2 * time.Second,
		3:  4 * time.Second,
		10: 5 * time.Minute,
	}
	for n, lo := range lower {
		hi := lo + lo/2
		if got := fn(n); got < lo || got > hi {
			t.Errorf("backoff(%d)=%v out of [%v,%v]", n, got, lo, hi)
		}
	}
}

func TestInSession(t *testing.T) {
	mon := func(h, m int) time.Time {
		return time.Date(2026, 9, 7, h, m, 0, 0, time.FixedZone("CST", 8*3600))
	}
	if !inSession(mon(10, 0)) || !inSession(mon(14, 30)) {
		t.Error("weekday market hours should be in session")
	}
	if inSession(mon(8, 0)) || inSession(mon(12, 10)) || inSession(mon(16, 0)) {
		t.Error("off-hours should not be in session")
	}
	sat := time.Date(2026, 9, 12, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	if inSession(sat) {
		t.Error("weekend should not be in session")
	}
}

type traceIngest struct {
	ticks  []*domain.Tick
	traces []string
}

func (f *traceIngest) Ingest(ctx context.Context, ticks []*domain.Tick) (int, error) {
	f.traces = append(f.traces, obs.TraceFromCtx(ctx))
	f.ticks = append(f.ticks, ticks...)
	return 0, nil
}

func TestPollerZeroMaxBatchFallsBackAndDoesNotLoop(t *testing.T) {
	requests := 0
	c := newClientWith(rtFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return respJSON(snapshotOK)
	}))
	ingest := newFakeIngest(1 << 30)
	p := NewPoller(c, ingest, nil,
		[]string{"600000", "000001", "300750", "600519", "601318"},
		time.Second, 0, time.Second, time.Second, 0, false)

	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		done <- p.pollOnce(ctx)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("pollOnce failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("maxBatch<=0 caused pollOnce to loop forever")
	}
	if requests != 1 || ingest.total() != 2 {
		t.Fatalf("requests=%d ticks=%d want 1/2", requests, ingest.total())
	}

	p.maxBatch = -5
	requests = 0
	if err := p.pollOnce(context.Background()); err != nil {
		t.Fatalf("pollOnce with negative maxBatch: %v", err)
	}
	if requests != 1 {
		t.Fatalf("requests=%d want 1", requests)
	}
}

func TestPollerPropagatesTraceIDPerBatch(t *testing.T) {
	c := newClientWith(func(*http.Request) (*http.Response, error) {
		return respJSON(snapshotOK)
	})
	rec := &traceIngest{}
	p := NewPoller(c, rec, nil, []string{"600000", "000001"},
		time.Second, 0, time.Second, time.Second, 1, false)

	if err := p.pollOnce(context.Background()); err != nil {
		t.Fatalf("pollOnce: %v", err)
	}
	if len(rec.traces) != 2 {
		t.Fatalf("batches=%d want 2", len(rec.traces))
	}
	if rec.traces[0] == "" || rec.traces[1] == "" || rec.traces[0] == rec.traces[1] {
		t.Fatalf("expected distinct non-empty traces per batch, got %v", rec.traces)
	}
	for i, tk := range rec.ticks {
		batch := i / 2
		if tk.TraceId == "" || tk.TraceId != rec.traces[batch] {
			t.Fatalf("tick %d TraceId=%q want %q", i, tk.TraceId, rec.traces[batch])
		}
	}
}

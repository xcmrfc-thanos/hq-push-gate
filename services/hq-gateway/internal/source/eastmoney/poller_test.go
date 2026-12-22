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

// fakeIngest 记录收到的 tick，并在达到数量时关闭 done。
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

// failingThenOK RoundTripper：前 failN 次返回 500，之后返回正常快照。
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
		1*time.Millisecond, // interval
		0,                  // minGap
		1*time.Millisecond, // backoff base
		5*time.Millisecond, // backoff max
		80, false)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = p.Run(ctx) }()

	select {
	case <-ingest.done:
		if failN != 0 {
			t.Errorf("失败次数未耗尽: %d", failN)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("退避恢复失败，仅收到 %d 个 tick", ingest.total())
	}
}

func TestPollerStopsOnContextCancel(t *testing.T) {
	ingest := newFakeIngest(1 << 30) // 永不满足
	c := newClientWith(failingThenOK(new(int)))
	p := NewPoller(c, ingest, nil, []string{"600000"}, time.Millisecond, 0, time.Millisecond, time.Millisecond, 80, false)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("取消后应返回 nil，得到 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 Run 未退出")
	}
}

func TestBackoffCurve(t *testing.T) {
	fn := backoffFn(1*time.Second, 5*time.Minute)
	lower := map[int]time.Duration{
		1:  1 * time.Second, // base
		2:  2 * time.Second, // base<<1
		3:  4 * time.Second,
		10: 5 * time.Minute, // base*2^9=512s 触发封顶 5m
	}
	for n, lo := range lower {
		hi := lo + lo/2 // 抖动上限 +50%
		if got := fn(n); got < lo || got > hi {
			t.Errorf("backoff(%d)=%v 超出 [%v,%v]", n, got, lo, hi)
		}
	}
}

func TestInSession(t *testing.T) {
	// 2026-09-07 是周一，2026-09-12 是周六
	mon := func(h, m int) time.Time {
		return time.Date(2026, 9, 7, h, m, 0, 0, time.FixedZone("CST", 8*3600))
	}
	if !inSession(mon(10, 0)) {
		t.Error("周一 10:00 应在交易时段")
	}
	if !inSession(mon(14, 30)) {
		t.Error("周一 14:30 应在交易时段")
	}
	if inSession(mon(8, 0)) || inSession(mon(12, 10)) || inSession(mon(16, 0)) {
		t.Error("非交易时段判断错误（盘前/午休/盘后）")
	}
	sat := time.Date(2026, 9, 12, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	if inSession(sat) {
		t.Error("周六不应在交易时段")
	}
}

// traceIngest 记录每个批次的 ctx trace 与收到的 tick。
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
	if requests != 1 {
		t.Fatalf("requests=%d want 1 (默认安全批次一次抓完)", requests)
	}
	if ingest.total() != 2 {
		t.Fatalf("ticks=%d want 2", ingest.total())
	}

	// 负值同样回退安全批次，避免 i += maxBatch 死循环。
	p.maxBatch = -5
	requests = 0
	if err := p.pollOnce(context.Background()); err != nil {
		t.Fatalf("pollOnce with negative maxBatch: %v", err)
	}
	if requests != 1 {
		t.Fatalf("requests=%d want 1 for negative maxBatch", requests)
	}
}

func TestPollerPropagatesTraceIDPerBatch(t *testing.T) {
	c := newClientWith(func(*http.Request) (*http.Response, error) {
		return respJSON(snapshotOK)
	})
	rec := &traceIngest{}
	p := NewPoller(c, rec, nil, []string{"600000", "000001"},
		0, 0, time.Second, time.Second, 1, false)

	if err := p.pollOnce(context.Background()); err != nil {
		t.Fatalf("pollOnce: %v", err)
	}
	if len(rec.traces) != 2 {
		t.Fatalf("batches=%d want 2", len(rec.traces))
	}
	for i, tr := range rec.traces {
		if tr == "" {
			t.Fatalf("batch %d ctx trace empty", i)
		}
	}
	if rec.traces[0] == rec.traces[1] {
		t.Fatalf("each batch should carry its own trace id, both=%q", rec.traces[0])
	}
	// 每批 snapshotOK 返回 2 个 tick，所有 tick 的 TraceId 必须与该批 ctx trace 一致。
	for i, tk := range rec.ticks {
		batch := i / 2
		if tk.TraceId == "" {
			t.Fatalf("tick %d TraceId empty", i)
		}
		if tk.TraceId != rec.traces[batch] {
			t.Fatalf("tick %d TraceId=%q want batch trace=%q", i, tk.TraceId, rec.traces[batch])
		}
	}
}

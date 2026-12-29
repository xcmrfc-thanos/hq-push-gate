package application

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

type blockingMailSender struct {
	mu      sync.Mutex
	n       int
	traces  []string
	started chan struct{}
	release chan struct{}
}

func (s *blockingMailSender) Name() string { return "mail" }
func (s *blockingMailSender) Send(ctx context.Context, _ channel.OutboundMessage) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	s.mu.Lock()
	s.n++
	call := s.n
	s.traces = append(s.traces, obs.TraceFromCtx(ctx))
	s.mu.Unlock()
	if call == 1 {
		close(s.started)
		<-s.release
	}
	return "mail-ok", nil
}
func (s *blockingMailSender) snapshot() (int, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n, append([]string(nil), s.traces...)
}

func TestDispatcherGracefulShutdownDrainsDetachedContextKeepingTrace(t *testing.T) {
	store := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"}, email: "u@example.com"}
	mail := &blockingMailSender{started: make(chan struct{}), release: make(chan struct{})}
	d := NewDispatcher(store, testRegistry(mail, nil, nil, nil, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{JobTimeout: 2 * time.Second},
		obs.NewLogger("test"), obs.NewMetrics())
	workerCtx, cancelWorkers := context.WithCancel(context.Background())
	d.Start(workerCtx, 1, 10)

	callerCtx, cancelCaller := context.WithCancel(obs.WithTrace(context.Background(), "0123456789abcdef0123456789abcdef"))
	d.DispatchAsync(callerCtx, delivery(), "rule-1", "", "")
	select {
	case <-mail.started:
	case <-time.After(2 * time.Second):
		t.Fatal("first dispatch did not reach sender")
	}
	evt2 := delivery()
	evt2.EventId = "evt-2"
	evt3 := delivery()
	evt3.EventId = "evt-3"
	d.DispatchAsync(callerCtx, evt2, "rule-2", "", "")
	d.DispatchAsync(callerCtx, evt3, "rule-3", "", "")

	// 取消调用方与 worker 上下文：已入队任务因 WithoutCancel 仍必须成功排空并保留 trace。
	cancelCaller()
	cancelWorkers()
	close(mail.release)

	done := make(chan struct{})
	go func() {
		d.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("dispatcher shutdown drain timed out")
	}
	n, traces := mail.snapshot()
	if n != 3 {
		t.Fatalf("drained sends = %d, want 3", n)
	}
	for i, tid := range traces {
		if tid != "0123456789abcdef0123456789abcdef" {
			t.Fatalf("trace[%d] = %q, want preserved trace", i, tid)
		}
	}
}

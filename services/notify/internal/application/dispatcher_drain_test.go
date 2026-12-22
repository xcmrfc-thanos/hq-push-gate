package application

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/channel"
)

type blockingMailSender struct {
	mu      sync.Mutex
	n       int
	started chan struct{}
	release chan struct{}
}

func (s *blockingMailSender) Name() string { return "mail" }
func (s *blockingMailSender) Send(_ context.Context, _ channel.OutboundMessage) (string, error) {
	s.mu.Lock()
	s.n++
	call := s.n
	s.mu.Unlock()
	if call == 1 {
		close(s.started)
		<-s.release
	}
	return "mail-ok", nil
}
func (s *blockingMailSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

func TestDispatcherGracefulShutdownDrainsResidualQueue(t *testing.T) {
	store := &fakeDispatchStore{vip: &VipRow{PlanType: "free", ChannelDefault: "email"}, email: "u@example.com"}
	mail := &blockingMailSender{started: make(chan struct{}), release: make(chan struct{})}
	d := NewDispatcher(store, mail, nil, nil, nil,
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), obs.NewMetrics())
	ctx, cancel := context.WithCancel(context.Background())
	d.Start(ctx, 1, 10)

	// 第一个任务阻塞 worker；随后队列中堆积 2 个待处理任务
	d.DispatchAsync(context.Background(), delivery(), "rule-1", "")
	select {
	case <-mail.started:
	case <-time.After(2 * time.Second):
		t.Fatal("first dispatch did not reach sender")
	}
	evt2 := delivery()
	evt2.EventId = "evt-2"
	evt3 := delivery()
	evt3.EventId = "evt-3"
	d.DispatchAsync(context.Background(), evt2, "rule-2", "")
	d.DispatchAsync(context.Background(), evt3, "rule-3", "")

	cancel() // 停机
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
	if got := mail.count(); got != 3 {
		t.Fatalf("drained sends = %d, want 3 (residual queue must not be dropped)", got)
	}
}

func TestDispatcherReusesSingletonWecomSender(t *testing.T) {
	d, _ := newTestDispatcher(&VipRow{PlanType: "free", ChannelDefault: "email"},
		&fakeChSender{name: "mail"}, nil, nil, nil)
	if d.wecom == nil {
		t.Fatal("wecom sender singleton must be initialized once in NewDispatcher")
	}
	if d.imSender("wecom", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=x") != d.wecom {
		t.Fatal("imSender(wecom) must return singleton wecom sender")
	}
}

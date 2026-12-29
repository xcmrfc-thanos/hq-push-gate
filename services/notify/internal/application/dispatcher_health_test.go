package application

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

type healthFakeStore struct {
	*fakeDispatchStore
	mu        sync.Mutex
	streaks   map[string]int
	successes []string
	failures  []int
}

func (h *healthFakeStore) RecordEndpointSuccess(_ context.Context, endpointID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.streaks == nil {
		h.streaks = make(map[string]int)
	}
	h.streaks[endpointID] = 0
	h.successes = append(h.successes, endpointID)
	return nil
}

func (h *healthFakeStore) RecordEndpointFailure(_ context.Context, endpointID string, _ int) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.streaks == nil {
		h.streaks = make(map[string]int)
	}
	h.streaks[endpointID]++
	v := h.streaks[endpointID]
	h.failures = append(h.failures, v)
	return v, nil
}

func TestEndpointHealthAtomicStoreDegradesAtTenAndHealsOnSuccess(t *testing.T) {
	m := obs.NewMetrics()
	store := &healthFakeStore{fakeDispatchStore: &fakeDispatchStore{
		vip:   &VipRow{PlanType: "vip1", ChannelDefault: "email"},
		email: "u@example.com",
		endpoints: []*WebhookEndpointRow{{
			ID: "ep-health", UserID: "u", EndpointType: "feishu",
			URL: "https://open.feishu.cn/hook/a",
		}},
	}}
	feishu := &signalSender{name: "feishu", sent: make(chan string, 1), failed: channel.ErrChannelUnavailable}
	d := NewDispatcher(store, testRegistry(&fakeChSender{name: "mail"}, nil, nil, feishu, nil),
		channel.NewCircuitBreaker(nil, channel.Limits{}), DispatchConfig{}, obs.NewLogger("test"), m)

	for i := 0; i < endpointDegradeThreshold; i++ {
		ev := delivery()
		ev.EventId = fmt.Sprintf("evt-health-%d", i)
		d.Dispatch(context.Background(), ev, "rule-1", "webhook", `["ep-health"]`)
	}
	if len(store.failures) != endpointDegradeThreshold || store.failures[endpointDegradeThreshold-1] != 10 {
		t.Fatalf("unexpected atomic failure counts: %v", store.failures)
	}
	if got := counterValue(t, d.endpointDegraded.WithLabelValues()); got != 1 {
		t.Fatalf("notify_endpoint_degraded_total = %v, want 1", got)
	}

	feishu.setErr(nil)
	d.Dispatch(context.Background(), delivery(), "rule-1", "webhook", `["ep-health"]`)
	if len(store.successes) != 1 || store.successes[0] != "ep-health" {
		t.Fatalf("success must heal endpoint: %v", store.successes)
	}

	feishu.setErr(channel.ErrChannelUnavailable)
	d.Dispatch(context.Background(), delivery(), "rule-1", "webhook", `["ep-health"]`)
	if last := store.failures[len(store.failures)-1]; last != 1 {
		t.Fatalf("after heal streak must restart at 1, got %d", last)
	}
}

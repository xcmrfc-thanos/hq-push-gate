package transport

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
)

type fakeRawPublisher struct {
	topic   string
	key     string
	value   []byte
	headers []kafka.Header
	failErr error
	calls   int
}

func (f *fakeRawPublisher) PublishRaw(_ context.Context, topic, key string, value []byte, headers ...kafka.Header) error {
	f.calls++
	f.topic, f.key, f.value = topic, key, value
	f.headers = append([]kafka.Header(nil), headers...)
	return f.failErr
}

type fakeDLQPublisher struct {
	attempts int
	failures int
	key      []byte
	payload  []byte
	reason   string
	onFail   func()
}

func (f *fakeDLQPublisher) DeadLetterWithErr(_ context.Context, _ string, key, payload []byte, reason string) error {
	f.attempts++
	f.key = append([]byte(nil), key...)
	f.payload = append([]byte(nil), payload...)
	f.reason = reason
	if f.attempts <= f.failures {
		if f.onFail != nil {
			f.onFail()
		}
		return errors.New("dlq broker unavailable")
	}
	return nil
}

func testRetryCounter() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "notify_test_retries_total", Help: "test retries",
	}, nil)
}

func TestPublishRetryStripsOldHeadersAndPreservesTraceparent(t *testing.T) {
	evt := &hqv1.AlertEvent{EventId: "evt-1", RuleId: "rule-1", Symbol: "600000"}
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	m := kafka.Message{
		Key:   []byte("k1"),
		Value: []byte("old"),
		Headers: []kafka.Header{
			{Key: "x-retry-count", Value: []byte("1")},
			{Key: "x-retry-at", Value: []byte("2000-01-01T00:00:00Z")},
			{Key: obs.TraceparentHeader, Value: []byte(tp)},
			{Key: "X-Retry-Count", Value: []byte("2")},
		},
	}
	pub := &fakeRawPublisher{}
	if err := publishRetry(context.Background(), pub, contract.TopicAlertEvent, &m, evt, testRetryCounter()); err != nil {
		t.Fatalf("publishRetry error: %v", err)
	}
	if pub.topic != contract.TopicNotifyRetry || pub.key != "k1" {
		t.Fatalf("topic/key = %q/%q", pub.topic, pub.key)
	}
	var counts, ats int
	var gotTP string
	for _, h := range pub.headers {
		switch h.Key {
		case "x-retry-count":
			counts++
			if string(h.Value) != "3" {
				t.Fatalf("x-retry-count = %q, want 3", h.Value)
			}
		case "x-retry-at":
			ats++
			if _, err := time.Parse(time.RFC3339, string(h.Value)); err != nil {
				t.Fatalf("invalid x-retry-at %q: %v", h.Value, err)
			}
		case obs.TraceparentHeader:
			gotTP = string(h.Value)
		}
	}
	if counts != 1 || ats != 1 || gotTP != tp {
		t.Fatalf("headers mismatch: count=%d at=%d tp=%q", counts, ats, gotTP)
	}
	var out hqv1.AlertEvent
	if err := proto.Unmarshal(pub.value, &out); err != nil || out.EventId != "evt-1" {
		t.Fatalf("payload unmarshal: %v evtId=%q", err, out.GetEventId())
	}
}

func TestPublishRetryRepeatedAndDeadLetterBackoff(t *testing.T) {
	const maxRetry = 3
	evt := &hqv1.AlertEvent{EventId: "evt-multi", RuleId: "rule-multi"}
	m := kafka.Message{Key: []byte("k-multi"), Value: []byte("v")}
	for retries := 0; ; {
		count := retryCount(&m) + 1
		if count > maxRetry {
			if retries != maxRetry {
				t.Fatalf("retries = %d, want %d", retries, maxRetry)
			}
			break
		}
		pub := &fakeRawPublisher{}
		if err := publishRetry(context.Background(), pub, contract.TopicNotifyRetry, &m, evt, testRetryCounter()); err != nil {
			t.Fatalf("publishRetry #%d: %v", count, err)
		}
		retries++
		m = kafka.Message{Key: []byte(pub.key), Value: pub.value, Headers: pub.headers}
	}

	dlq := &fakeDLQPublisher{failures: 2}
	if err := deadLetterWithBackoffTiming(context.Background(), slog.Default(), dlq,
		contract.TopicAlertEvent, m.Key, m.Value, errors.New("max retry exceeded"),
		time.Millisecond, 2*time.Millisecond); err != nil || dlq.attempts != 3 {
		t.Fatalf("dlq backoff mismatch: attempts=%d err=%v", dlq.attempts, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	dlqCancel := &fakeDLQPublisher{failures: 100, onFail: cancel}
	if err := deadLetterWithBackoffTiming(ctx, slog.Default(), dlqCancel,
		contract.TopicAlertEvent, []byte("k"), []byte("p"), errors.New("boom"),
		time.Second, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestWaitRetryAtAndConsumeBackoff(t *testing.T) {
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	m := &kafka.Message{Headers: []kafka.Header{
		{Key: "x-retry-at", Value: []byte(future)},
		{Key: "x-retry-at", Value: []byte(past)},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := waitRetryAt(ctx, m); err != nil {
		t.Fatalf("waitRetryAt should use last header, got %v", err)
	}
	want := []time.Duration{
		200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond,
		1600 * time.Millisecond, 3200 * time.Millisecond, 5 * time.Second, 5 * time.Second,
	}
	var d time.Duration
	for i, w := range want {
		d = nextConsumeBackoff(d)
		if d != w {
			t.Fatalf("step %d backoff = %s, want %s", i, d, w)
		}
	}
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if sleepWithContext(cctx, time.Hour) {
		t.Fatal("sleepWithContext should return false on canceled ctx")
	}
}

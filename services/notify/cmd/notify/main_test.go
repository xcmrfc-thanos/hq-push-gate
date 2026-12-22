package main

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

func testCounter() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "notify_test_retries_total", Help: "test retries",
	}, nil)
}

func TestPublishRetryStripsOldHeadersAndAppendsSingleNewPair(t *testing.T) {
	evt := &hqv1.AlertEvent{EventId: "evt-1", RuleId: "rule-1", Symbol: "600000"}
	m := kafka.Message{
		Key:   []byte("k1"),
		Value: []byte("old"),
		Headers: []kafka.Header{
			{Key: "x-retry-count", Value: []byte("1")},
			{Key: "x-retry-at", Value: []byte("2000-01-01T00:00:00Z")},
			{Key: "x-trace-id", Value: []byte("trace-1")},
			{Key: "X-Retry-Count", Value: []byte("2")},
		},
	}
	pub := &fakeRawPublisher{}
	if err := publishRetry(context.Background(), pub, contract.TopicAlertEvent, &m, evt, testCounter()); err != nil {
		t.Fatalf("publishRetry error: %v", err)
	}
	if pub.topic != contract.TopicNotifyRetry || pub.key != "k1" {
		t.Fatalf("topic/key = %q/%q", pub.topic, pub.key)
	}
	var counts, ats int
	for _, h := range pub.headers {
		switch h.Key {
		case "x-retry-count":
			counts++
			if string(h.Value) != "3" { // 最后一条旧计数 2 + 1
				t.Fatalf("x-retry-count = %q, want 3", h.Value)
			}
		case "x-retry-at":
			ats++
			if _, err := time.Parse(time.RFC3339, string(h.Value)); err != nil {
				t.Fatalf("invalid x-retry-at %q: %v", h.Value, err)
			}
		case "x-trace-id":
			if string(h.Value) != "trace-1" {
				t.Fatalf("trace header lost: %q", h.Value)
			}
		}
	}
	if counts != 1 || ats != 1 {
		t.Fatalf("retry headers not deduplicated: count=%d at=%d headers=%+v", counts, ats, pub.headers)
	}
	// 消息体仍是合法 AlertEvent protobuf
	var out hqv1.AlertEvent
	if err := proto.Unmarshal(pub.value, &out); err != nil || out.EventId != "evt-1" {
		t.Fatalf("payload unmarshal: %v evtId=%q", err, out.GetEventId())
	}
}

func TestPublishRetryRepeatedRetriesIncrementCountAndFinallyDeadLetter(t *testing.T) {
	const maxRetry = 3
	evt := &hqv1.AlertEvent{EventId: "evt-multi", RuleId: "rule-multi"}
	m := kafka.Message{Key: []byte("k-multi"), Value: []byte("v")}
	retries := 0
	var lastVal []byte
	for {
		count := retryCount(&m) + 1
		if count > maxRetry {
			break
		}
		pub := &fakeRawPublisher{}
		if err := publishRetry(context.Background(), pub, contract.TopicNotifyRetry, &m, evt, testCounter()); err != nil {
			t.Fatalf("publishRetry #%d: %v", count, err)
		}
		retries++
		if retries > maxRetry+1 {
			t.Fatalf("retry loop did not terminate")
		}
		if got := retryCount(&kafka.Message{Headers: pub.headers}); got != count {
			t.Fatalf("published retry count = %d, want %d (headers=%+v)", got, count, pub.headers)
		}
		// 模拟下一轮消费到的消息 = 本次转投结果（保留完整 headers）
		lastVal = append([]byte(nil), pub.value...)
		m = kafka.Message{Key: []byte(pub.key), Value: pub.value, Headers: pub.headers}
	}
	if retries != maxRetry {
		t.Fatalf("retries = %d, want %d", retries, maxRetry)
	}
	if got := retryCount(&m); got != maxRetry {
		t.Fatalf("final retryCount = %d, want %d", got, maxRetry)
	}
	dlq := &fakeDLQPublisher{}
	if err := deadLetterWithBackoffTiming(context.Background(), slog.Default(), dlq,
		contract.TopicNotifyRetry, m.Key, m.Value, errors.New("max retry exceeded"),
		time.Millisecond, 2*time.Millisecond); err != nil {
		t.Fatalf("deadLetter error: %v", err)
	}
	if dlq.attempts != 1 || string(dlq.key) != "k-multi" || string(dlq.payload) != string(lastVal) ||
		dlq.reason != "max retry exceeded" {
		t.Fatalf("unexpected DLQ call: %+v", dlq)
	}
}

func TestRetryCountAndWaitRetryAtUseLastHeader(t *testing.T) {
	m := &kafka.Message{Headers: []kafka.Header{
		{Key: "x-retry-count", Value: []byte("1")},
		{Key: "x-retry-count", Value: []byte("4")},
	}}
	if got := retryCount(m); got != 4 {
		t.Fatalf("retryCount = %d, want last header value 4", got)
	}
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	m2 := &kafka.Message{Headers: []kafka.Header{
		{Key: "x-retry-at", Value: []byte(future)}, // 旧头：若误读会等待 30s
		{Key: "x-retry-at", Value: []byte(past)},   // 新头：已到期应立即返回
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := waitRetryAt(ctx, m2); err != nil {
		t.Fatalf("waitRetryAt should use last (already due) header, got err=%v after %s", err, time.Since(start))
	}
	if time.Since(start) > 150*time.Millisecond {
		t.Fatalf("waitRetryAt waited %s, expected immediate return from last header", time.Since(start))
	}
}

func TestDeadLetterWithBackoffRetriesUntilSuccess(t *testing.T) {
	dlq := &fakeDLQPublisher{failures: 2}
	err := deadLetterWithBackoffTiming(context.Background(), slog.Default(), dlq,
		contract.TopicAlertEvent, []byte("k"), []byte("p"), errors.New("bad payload"),
		time.Millisecond, 2*time.Millisecond)
	if err != nil {
		t.Fatalf("expected eventual success, got %v", err)
	}
	if dlq.attempts != 3 {
		t.Fatalf("attempts = %d, want 3", dlq.attempts)
	}
}

func TestDeadLetterWithBackoffStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	dlq := &fakeDLQPublisher{failures: 100, onFail: cancel}
	err := deadLetterWithBackoffTiming(ctx, slog.Default(), dlq,
		contract.TopicAlertEvent, []byte("k"), []byte("p"), errors.New("boom"),
		time.Second, time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if dlq.attempts != 1 {
		t.Fatalf("attempts = %d, want 1", dlq.attempts)
	}
}

func TestNextConsumeBackoffSequence200msTo5s(t *testing.T) {
	d := time.Duration(0)
	want := []time.Duration{
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		1600 * time.Millisecond,
		3200 * time.Millisecond,
		5 * time.Second,
		5 * time.Second,
	}
	for i, w := range want {
		d = nextConsumeBackoff(d)
		if d != w {
			t.Fatalf("step %d backoff = %s, want %s", i, d, w)
		}
	}
}

func TestSleepWithContextHonorsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepWithContext(ctx, time.Hour) {
		t.Fatal("sleepWithContext should return false on canceled ctx")
	}
}

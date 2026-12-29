package application

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/outbox-publisher/internal/domain"
	"github.com/hqpush/gate/services/outbox-publisher/internal/infrastructure/httpnotify"
)

type failedMark struct {
	id     string
	reason string
	next   time.Time
}

type deferredMark struct {
	id     string
	reason string
	next   time.Time
}

type deadMark struct {
	id     string
	reason string
}

type recordingStore struct {
	mu        sync.Mutex
	published []string
	failed    []failedMark
	deferred  []deferredMark
	dead      []deadMark
}

func (s *recordingStore) ClaimPending(context.Context, int, int) ([]*domain.OutboxRow, error) {
	return nil, nil
}
func (s *recordingStore) CleanupBefore(context.Context, time.Time, int) (int64, error) { return 0, nil }

func (s *recordingStore) MarkPublished(_ context.Context, id string, _ time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.published = append(s.published, id)
	return true, nil
}

func (s *recordingStore) MarkFailed(_ context.Context, id string, _ time.Time, reason string, next time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed = append(s.failed, failedMark{id: id, reason: reason, next: next})
	return true, nil
}

func (s *recordingStore) MarkDeferred(_ context.Context, id string, _ time.Time, reason string, next time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deferred = append(s.deferred, deferredMark{id: id, reason: reason, next: next})
	return true, nil
}

func (s *recordingStore) MarkDead(_ context.Context, id string, _ time.Time, reason string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dead = append(s.dead, deadMark{id: id, reason: reason})
	return true, nil
}

type rulePubFunc func(context.Context, *hqv1.RuleMsg) error

func (f rulePubFunc) PublishRule(ctx context.Context, msg *hqv1.RuleMsg) error { return f(ctx, msg) }

func userDeleteRow(id, userID string, retryCount int) *domain.OutboxRow {
	return &domain.OutboxRow{
		ID:          id,
		AggregateID: userID,
		EventType:   domain.EventTypeUserDataDelete,
		EventKey:    "user-delete:" + userID,
		Payload:     `{"user_id":"` + userID + `"}`,
		RetryCount:  retryCount,
		UpdatedAt:   time.Now(),
	}
}

func newTestProcessor(
	store OutboxStore,
	log *slog.Logger,
	notifyURL, token string,
	kafkaBreaker, notifyBreaker *resilience.Breaker,
	publish func(context.Context, *hqv1.RuleMsg) error,
) *EventProcessor {
	if kafkaBreaker == nil {
		kafkaBreaker = resilience.NewBreaker("test_kafka", resilience.DefaultConfig(), nil)
	}
	if notifyBreaker == nil {
		notifyBreaker = resilience.NewBreaker("test_notify", resilience.DefaultConfig(), nil)
	}
	var pub RulePublisher
	if publish != nil {
		pub = rulePubFunc(publish)
	}
	handlers := DefaultHandlers(pub, kafkaBreaker, httpnotify.NewClient(notifyURL, token, nil), notifyBreaker)
	return NewEventProcessor(store, log, handlers, 100*time.Millisecond, Hooks{})
}

func TestWriteBackContextAndBreakerOpenDelay(t *testing.T) {
	parent, cancel := context.WithCancel(obs.WithTrace(context.Background(), "trace-abc"))
	cancel()

	wb, wbCancel := WriteBackContext(parent)
	defer wbCancel()
	if wb.Err() != nil {
		t.Fatalf("write-back ctx must not inherit parent cancellation: %v", wb.Err())
	}
	if got := obs.TraceFromCtx(wb); got != "trace-abc" {
		t.Fatalf("write-back ctx dropped trace_id: %q", got)
	}
	deadline, ok := wb.Deadline()
	if !ok {
		t.Fatal("write-back ctx must have a deadline")
	}
	if remaining := time.Until(deadline); remaining <= 0 || remaining > 3*time.Second {
		t.Fatalf("write-back ctx timeout out of bounds: %v", remaining)
	}

	b := resilience.NewBreaker("outbox_test", resilience.DefaultConfig(), nil)
	if got := BreakerOpenDelay(b, 100*time.Millisecond); got != b.Config().OpenTimeout || got < time.Second {
		t.Fatalf("BreakerOpenDelay = %v, want cooldown %v", got, b.Config().OpenTimeout)
	}
}

func TestProcessUserDataDeleteSuccessAndTraceparent(t *testing.T) {
	type reqInfo struct{ method, path, token, traceparent string }
	hit := make(chan reqInfo, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit <- reqInfo{
			method:      r.Method,
			path:        r.URL.EscapedPath(),
			token:       r.Header.Get("X-Internal-Token"),
			traceparent: r.Header.Get(obs.TraceparentHeader),
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	store := &recordingStore{}
	p := newTestProcessor(store, nil, srv.URL+"/", "secret-token", nil, nil, nil)
	ctx := obs.WithTrace(context.Background(), "0123456789abcdef0123456789abcdef")
	p.Process(ctx, userDeleteRow("evt-1", "u-42", 0))

	got := <-hit
	if got.method != http.MethodDelete || got.path != "/internal/v1/users/u-42/data" {
		t.Fatalf("unexpected notify request: %+v", got)
	}
	if got.token != "secret-token" {
		t.Fatalf("X-Internal-Token=%q, want secret-token", got.token)
	}
	if gotID := obs.TraceIDFromTraceparent(got.traceparent); gotID != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("traceparent=%q (parsed %q), want propagated trace id", got.traceparent, gotID)
	}
	if len(store.published) != 1 || store.published[0] != "evt-1" {
		t.Fatalf("expected MarkPublished(evt-1), got published=%v", store.published)
	}
}

func TestProcessUserDataDeleteRetryDeadDeferAndNoDuplicateTraceLog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "notify unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))

	cfg := resilience.DefaultConfig()
	cfg.MaxFailures = 2
	cfg.OpenTimeout = 30 * time.Second
	b := resilience.NewBreaker("test_notify_open", cfg, nil)

	store := &recordingStore{}
	p := newTestProcessor(store, log, srv.URL, "token", nil, b, nil)
	before := time.Now()
	p.Process(obs.WithTrace(context.Background(), "abcdef0123456789"), userDeleteRow("evt-retry", "u-7", 1))
	p.Process(obs.WithTrace(context.Background(), "abcdef0123456789"), userDeleteRow("evt-dead", "u-9", domain.MaxRetry-1))
	p.Process(obs.WithTrace(context.Background(), "abcdef0123456789"), userDeleteRow("evt-defer", "u-10", 0))

	if len(store.failed) != 1 || store.failed[0].id != "evt-retry" || store.failed[0].next.Sub(before) < 20*time.Second {
		t.Fatalf("unexpected failed writes: %+v", store.failed)
	}
	if len(store.dead) != 1 || store.dead[0].id != "evt-dead" {
		t.Fatalf("unexpected dead writes: %+v", store.dead)
	}
	if len(store.deferred) != 1 || store.deferred[0].id != "evt-defer" {
		t.Fatalf("unexpected deferred writes: %+v", store.deferred)
	}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if strings.Count(line, `"trace_id"`) > 1 {
			t.Fatalf("duplicate trace_id key in log line: %s", line)
		}
	}
}

func TestProcessStrategyMapHandlesRuleUpsertDeleteAndUnknownType(t *testing.T) {
	store := &recordingStore{}
	var publishedMsgs []*hqv1.RuleMsg
	p := newTestProcessor(store, nil, "http://127.0.0.1:1", "token", nil, nil,
		func(_ context.Context, msg *hqv1.RuleMsg) error {
			publishedMsgs = append(publishedMsgs, msg)
			return nil
		})

	rows := []*domain.OutboxRow{
		{
			ID: "rule-upsert", EventType: domain.EventTypeRuleUpsert, UpdatedAt: time.Now(),
			Payload: `{"ruleId":"r-1","version":2,"op":"UPSERT","market":"A_SHARE","symbol":"600519","ruleType":"PRICE_ABOVE","condition":"{}","cooldownSec":60}`,
		},
		{
			ID: "rule-delete", EventType: domain.EventTypeRuleDelete, UpdatedAt: time.Now(),
			Payload: `{"ruleId":"r-2","version":3,"op":"DELETE","market":"A_SHARE","symbol":"000001","ruleType":"PRICE_ABOVE"}`,
		},
		{
			ID: "unknown-evt", EventType: "UNKNOWN_EVENT", UpdatedAt: time.Now(),
			Payload: `{}`,
		},
	}
	for _, r := range rows {
		p.Process(context.Background(), r)
	}
	if len(store.published) != 2 || store.published[0] != "rule-upsert" || store.published[1] != "rule-delete" {
		t.Fatalf("rule events not published: %v", store.published)
	}
	if len(publishedMsgs) != 2 || publishedMsgs[0].GetOp() != "UPSERT" || publishedMsgs[1].GetOp() != "DELETE" {
		t.Fatalf("unexpected rule messages: %+v", publishedMsgs)
	}
	if len(store.dead) != 1 || store.dead[0].id != "unknown-evt" || !strings.Contains(store.dead[0].reason, "unknown event type") {
		t.Fatalf("unknown event type must mark dead, got %+v", store.dead)
	}
}

func TestProcessUserDataDeletePoisonAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	cfg := resilience.DefaultConfig()
	cfg.Timeout = 40 * time.Millisecond
	b := resilience.NewBreaker("test_notify_timeout", cfg, nil)
	store := &recordingStore{}
	p := newTestProcessor(store, nil, srv.URL, "token", nil, b, nil)

	p.Process(context.Background(), &domain.OutboxRow{
		ID: "evt-poison", EventType: domain.EventTypeUserDataDelete, Payload: `{"user_id":""}`, UpdatedAt: time.Now(),
	})
	p.Process(context.Background(), userDeleteRow("evt-timeout", "u-3", 0))

	if len(store.dead) != 1 || store.dead[0].id != "evt-poison" {
		t.Fatalf("expected poison dead, got %+v", store.dead)
	}
	if len(store.failed) != 1 || !strings.Contains(strings.ToLower(store.failed[0].reason), "timeout") {
		t.Fatalf("expected timeout failure, got %+v", store.failed)
	}
}

type batchRecordingStore struct {
	recordingStore
	batchCalls int
	batchIDs   [][]string
}

func (s *batchRecordingStore) MarkPublishedBatch(_ context.Context, ids []string, _ []time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batchCalls++
	cp := append([]string(nil), ids...)
	s.batchIDs = append(s.batchIDs, cp)
	s.published = append(s.published, ids...)
	return int64(len(ids)), nil
}

type batchRulePub struct {
	singleCalls int
	batchCalls  int
	batches     [][]*hqv1.RuleMsg
}

func (p *batchRulePub) PublishRule(_ context.Context, msg *hqv1.RuleMsg) error {
	p.singleCalls++
	p.batches = append(p.batches, []*hqv1.RuleMsg{msg})
	return nil
}

func (p *batchRulePub) PublishRules(_ context.Context, msgs []*hqv1.RuleMsg) error {
	p.batchCalls++
	cp := append([]*hqv1.RuleMsg(nil), msgs...)
	p.batches = append(p.batches, cp)
	return nil
}

func TestProcessBatchCombinesConsecutiveRuleEvents(t *testing.T) {
	store := &batchRecordingStore{}
	pub := &batchRulePub{}
	handlers := DefaultHandlers(
		pub,
		resilience.NewBreaker("test_kafka_batch", resilience.DefaultConfig(), nil),
		httpnotify.NewClient("", "", nil),
		resilience.NewBreaker("test_notify_batch", resilience.DefaultConfig(), nil),
	)
	p := NewEventProcessor(store, nil, handlers, 100*time.Millisecond, Hooks{})
	now := time.Now()
	rows := []*domain.OutboxRow{
		{
			ID: "r-1", EventType: domain.EventTypeRuleUpsert, UpdatedAt: now,
			Payload: `{"ruleId":"1","version":1,"op":"UPSERT","market":"A_SHARE","symbol":"600519","ruleType":"PRICE_ABOVE","condition":"{}","cooldownSec":60}`,
		},
		{
			ID: "r-2", EventType: domain.EventTypeRuleDelete, UpdatedAt: now,
			Payload: `{"ruleId":"2","version":2,"op":"DELETE","market":"A_SHARE","symbol":"000001","ruleType":"PRICE_ABOVE"}`,
		},
		{
			ID: "r-poison", EventType: domain.EventTypeRuleUpsert, UpdatedAt: now,
			Payload: `{bad-json`,
		},
		{
			ID: "r-3", EventType: domain.EventTypeRuleUpsert, UpdatedAt: now,
			Payload: `{"ruleId":"3","version":1,"op":"UPSERT","market":"A_SHARE","symbol":"300750","ruleType":"PRICE_ABOVE","condition":"{}","cooldownSec":60}`,
		},
	}
	p.ProcessBatch(context.Background(), rows)

	if pub.batchCalls != 1 || pub.singleCalls != 0 {
		t.Fatalf("publish calls batch=%d single=%d, want 1/0", pub.batchCalls, pub.singleCalls)
	}
	if len(pub.batches) != 1 || len(pub.batches[0]) != 3 {
		t.Fatalf("published batch len=%d, want 3", len(pub.batches[0]))
	}
	if store.batchCalls != 1 || len(store.published) != 3 {
		t.Fatalf("MarkPublishedBatch calls=%d published=%v, want 1 / 3 rows", store.batchCalls, store.published)
	}
	if len(store.dead) != 1 || store.dead[0].id != "r-poison" {
		t.Fatalf("poison row must be marked dead, got %+v", store.dead)
	}
}

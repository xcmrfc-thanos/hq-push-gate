package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/outbox-publisher/internal/repository"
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

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func userDeleteRow(id, userID string, retryCount int) *repository.OutboxRow {
	return &repository.OutboxRow{
		ID:          id,
		AggregateID: userID,
		EventType:   eventTypeUserDataDelete,
		EventKey:    "user-delete:" + userID,
		Payload:     `{"user_id":"` + userID + `"}`,
		RetryCount:  retryCount,
		UpdatedAt:   time.Now(),
	}
}

func testProcessor(store outboxStore, notifyURL, token string, kafkaBreaker, notifyBreaker *resilience.Breaker,
	publish func(context.Context, *hqv1.RuleMsg) error) *eventProcessor {
	if kafkaBreaker == nil {
		kafkaBreaker = resilience.NewBreaker("test_kafka", resilience.DefaultConfig(), nil)
	}
	if notifyBreaker == nil {
		notifyBreaker = resilience.NewBreaker("test_notify", resilience.DefaultConfig(), nil)
	}
	var published, failures, dead int
	return &eventProcessor{
		store:         store,
		log:           testLogger(),
		kafkaBreaker:  kafkaBreaker,
		notifyBreaker: notifyBreaker,
		notify:        newNotifyClient(notifyURL, token, nil),
		publishRule:   publish,
		pollInterval:  100 * time.Millisecond,
		onPublished:   func() { published++ },
		onFailure:     func() { failures++ },
		onDead:        func() { dead++ },
	}
}

func TestProcessUserDataDeleteSuccessMarksPublished(t *testing.T) {
	type reqInfo struct{ method, path, token string }
	hit := make(chan reqInfo, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit <- reqInfo{method: r.Method, path: r.URL.EscapedPath(), token: r.Header.Get("X-Internal-Token")}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"deleted":{}}}`))
	}))
	defer srv.Close()

	store := &recordingStore{}
	p := testProcessor(store, srv.URL+"/", "secret-token", nil, nil, nil)
	p.process(context.Background(), userDeleteRow("evt-1", "u-42", 0))

	got := <-hit
	if got.method != http.MethodDelete || got.path != "/internal/v1/user-data/u-42" {
		t.Fatalf("unexpected notify request: %+v", got)
	}
	if got.token != "secret-token" {
		t.Fatalf("X-Internal-Token=%q, want secret-token", got.token)
	}
	if len(store.published) != 1 || store.published[0] != "evt-1" {
		t.Fatalf("expected MarkPublished(evt-1), got published=%v", store.published)
	}
	if len(store.failed) != 0 || len(store.deferred) != 0 || len(store.dead) != 0 {
		t.Fatalf("unexpected failure writes: failed=%v deferred=%v dead=%v", store.failed, store.deferred, store.dead)
	}
}

func TestProcessUserDataDeleteFailureRetriesWithExponentialBackoff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "notify unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	store := &recordingStore{}
	p := testProcessor(store, srv.URL, "token", nil, nil, nil)
	before := time.Now()
	p.process(context.Background(), userDeleteRow("evt-2", "u-7", 1))
	after := time.Now()

	if len(store.published) != 0 || len(store.dead) != 0 {
		t.Fatalf("failure must retry, not publish/dead: published=%v dead=%v", store.published, store.dead)
	}
	if len(store.failed) != 1 {
		t.Fatalf("expected one MarkFailed, got %v", store.failed)
	}
	f := store.failed[0]
	if !strings.Contains(f.reason, "503") {
		t.Fatalf("last_error should include HTTP status, got %q", f.reason)
	}
	// retry_count=1 => 1<<1 * 10s = 20s
	delay := f.next.Sub(before)
	if delay < 20*time.Second || f.next.Sub(after) > 20*time.Second+time.Second {
		t.Fatalf("backoff out of expected range: next=%v delay=%v", f.next, delay)
	}
}

func TestProcessUserDataDeleteExhaustedRetriesMarksDead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "still failing", http.StatusInternalServerError)
	}))
	defer srv.Close()

	store := &recordingStore{}
	p := testProcessor(store, srv.URL, "token", nil, nil, nil)
	p.process(context.Background(), userDeleteRow("evt-3", "u-9", maxRetry-1))

	if len(store.dead) != 1 || store.dead[0].id != "evt-3" {
		t.Fatalf("expected MarkDead(evt-3), got %v", store.dead)
	}
	if !strings.Contains(store.dead[0].reason, "500") {
		t.Fatalf("dead reason should include HTTP status, got %q", store.dead[0].reason)
	}
	if len(store.published) != 0 || len(store.failed) != 0 {
		t.Fatalf("exhausted event must not publish/retry: published=%v failed=%v", store.published, store.failed)
	}
}

func TestProcessUserDataDeleteBreakerOpenDefersWithoutBurningRetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer srv.Close()

	cfg := resilience.DefaultConfig()
	cfg.MaxFailures = 1
	cfg.OpenTimeout = 30 * time.Second
	b := resilience.NewBreaker("test_notify_open", cfg, nil)
	store := &recordingStore{}
	p := testProcessor(store, srv.URL, "token", nil, b, nil)

	p.process(context.Background(), userDeleteRow("evt-first", "u-1", 0))
	if b.State() != resilience.StateOpen {
		t.Fatalf("breaker should be open after failure, got %s", b.State())
	}
	p.process(context.Background(), userDeleteRow("evt-deferred", "u-2", 0))

	if len(store.failed) != 1 || store.failed[0].id != "evt-first" {
		t.Fatalf("expected first failure to MarkFailed, got %v", store.failed)
	}
	if len(store.deferred) != 1 || store.deferred[0].id != "evt-deferred" {
		t.Fatalf("expected breaker-open event to MarkDeferred, got %v", store.deferred)
	}
	if !strings.Contains(store.deferred[0].reason, "circuit open") {
		t.Fatalf("deferred reason should mention circuit open, got %q", store.deferred[0].reason)
	}
	if delay := time.Until(store.deferred[0].next); delay < 25*time.Second {
		t.Fatalf("deferred next retry should cover breaker cooldown, got %v", delay)
	}
	if len(store.published) != 0 || len(store.dead) != 0 {
		t.Fatalf("unexpected writes: published=%v dead=%v", store.published, store.dead)
	}
}

func TestProcessUserDataDeleteIsProtectedByBreakerTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	cfg := resilience.DefaultConfig()
	cfg.Timeout = 40 * time.Millisecond
	b := resilience.NewBreaker("test_notify_timeout", cfg, nil)
	store := &recordingStore{}
	p := testProcessor(store, srv.URL, "token", nil, b, nil)

	p.process(context.Background(), userDeleteRow("evt-timeout", "u-3", 0))

	if len(store.failed) != 1 {
		t.Fatalf("timeout should MarkFailed, got %v", store.failed)
	}
	if !strings.Contains(strings.ToLower(store.failed[0].reason), "timeout") {
		t.Fatalf("timeout reason expected, got %q", store.failed[0].reason)
	}
	if len(store.published) != 0 || len(store.dead) != 0 {
		t.Fatalf("timeout must not publish/dead: published=%v dead=%v", store.published, store.dead)
	}
}

func TestProcessUserDataDeletePoisonPayloadMarksDead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("poison payload must not call notify: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	for _, payload := range []string{`not-json`, `{}`, `{"user_id":""}`, `{"user_id":"   "}`} {
		store := &recordingStore{}
		p := testProcessor(store, srv.URL, "token", nil, nil, nil)
		r := &repository.OutboxRow{
			ID: "evt-poison", EventType: eventTypeUserDataDelete,
			Payload: payload, UpdatedAt: time.Now(),
		}
		p.process(context.Background(), r)
		if len(store.dead) != 1 || !strings.HasPrefix(store.dead[0].reason, "decode payload:") {
			t.Fatalf("payload %s: expected poison dead letter, got %v", payload, store.dead)
		}
		if len(store.published) != 0 || len(store.failed) != 0 {
			t.Fatalf("payload %s: unexpected writes: published=%v failed=%v", payload, store.published, store.failed)
		}
	}
}

func TestProcessUserDataDeleteWithoutConfigRetriesThenDead(t *testing.T) {
	store := &recordingStore{}
	p := testProcessor(store, "", "", nil, nil, nil)
	p.process(context.Background(), userDeleteRow("evt-unconfigured", "u-4", 0))
	if len(store.failed) != 1 || !strings.Contains(store.failed[0].reason, "not configured") {
		t.Fatalf("unconfigured notify should fail retryably, got %v", store.failed)
	}
	if len(store.published) != 0 {
		t.Fatalf("unconfigured notify must not MarkPublished: %v", store.published)
	}
}

func TestProcessRuleEventsRemainCompatible(t *testing.T) {
	store := &recordingStore{}
	var publishedMsgs []*hqv1.RuleMsg
	p := testProcessor(store, "http://127.0.0.1:1", "token", nil, nil,
		func(_ context.Context, msg *hqv1.RuleMsg) error {
			publishedMsgs = append(publishedMsgs, msg)
			return nil
		})

	rows := []*repository.OutboxRow{
		{
			ID: "rule-upsert", EventType: "RULE_UPSERT", UpdatedAt: time.Now(),
			Payload: `{"ruleId":"r-1","version":2,"op":"UPSERT","market":"A_SHARE","symbol":"600519","ruleType":"PRICE_ABOVE","condition":"{}","cooldownSec":60}`,
		},
		{
			ID: "rule-delete", EventType: "RULE_DELETE", UpdatedAt: time.Now(),
			Payload: `{"ruleId":"r-2","version":3,"op":"DELETE","market":"A_SHARE","symbol":"000001"}`,
		},
	}
	for _, r := range rows {
		p.process(context.Background(), r)
	}
	if len(store.published) != 2 || store.published[0] != "rule-upsert" || store.published[1] != "rule-delete" {
		t.Fatalf("rule events not published: %v", store.published)
	}
	if len(publishedMsgs) != 2 || publishedMsgs[0].GetOp() != "UPSERT" || publishedMsgs[1].GetOp() != "DELETE" {
		t.Fatalf("unexpected rule messages: %+v", publishedMsgs)
	}
	if len(store.failed) != 0 || len(store.dead) != 0 {
		t.Fatalf("unexpected failure writes: failed=%v dead=%v", store.failed, store.dead)
	}
}

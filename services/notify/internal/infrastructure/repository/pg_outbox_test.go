package repository

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hqpush/gate/services/notify/internal/domain"
)

func TestTruncateOutboxReasonRespectsUTF8AndLimit(t *testing.T) {
	if got := truncateOutboxReason("boom"); got != "boom" {
		t.Fatalf("short reason changed: %q", got)
	}
	got := truncateOutboxReason(strings.Repeat("中", 1000))
	if utf8.RuneCountInString(got) != 480 || !utf8.ValidString(got) {
		t.Fatalf("unexpected truncated reason len=%d valid=%v", utf8.RuneCountInString(got), utf8.ValidString(got))
	}
}

func TestClaimPendingExpiredUsesSkipLockedAndReclaimsTimedOut(t *testing.T) {
	store, fake := newFakeOutboxStore(t)
	now := time.Now()
	fake.rows = []*fakeOutboxRow{
		{
			ID: "timeout-1", AggregateID: "agg-1", EventType: domain.EventTypeRuleUpsert, EventKey: "rule:1:v1",
			Payload: "{}", Status: "PROCESSING", RetryCount: 1,
			CreatedAt: now.Add(-5 * time.Minute), UpdatedAt: now.Add(-90 * time.Second),
		},
		{
			ID: "fresh-1", AggregateID: "agg-2", EventType: domain.EventTypeRuleUpsert, EventKey: "rule:2:v1",
			Payload: "{}", Status: "PROCESSING", RetryCount: 1,
			CreatedAt: now.Add(-4 * time.Minute), UpdatedAt: now.Add(-10 * time.Second),
		},
		{
			ID: "pending-1", AggregateID: "agg-3", EventType: domain.EventTypeRuleUpsert, EventKey: "rule:3:v1",
			Payload: "{}", Status: "PENDING", RetryCount: 0, NextRetryAt: now.Add(-time.Second),
			CreatedAt: now.Add(-3 * time.Minute), UpdatedAt: now.Add(-3 * time.Minute),
		},
		{
			ID: "dead-1", AggregateID: "agg-4", EventType: domain.EventTypeRuleDelete, EventKey: "rule:4:v2",
			Payload: "{}", Status: "PROCESSING", RetryCount: 3,
			CreatedAt: now.Add(-2 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute),
		},
	}

	rows, err := store.ClaimPending(context.Background(), 10, 3)
	if err != nil {
		t.Fatalf("ClaimPending: %v", err)
	}
	byID := make(map[string]*domain.OutboxRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	if reclaimed := byID["timeout-1"]; reclaimed == nil || reclaimed.RetryCount != 2 {
		t.Fatalf("timed out row reclaim unexpected: %+v", reclaimed)
	}
	if pending := byID["pending-1"]; pending == nil || pending.RetryCount != 0 {
		t.Fatalf("pending row claim unexpected: %+v", pending)
	}
	if _, ok := byID["fresh-1"]; ok {
		t.Fatal("fresh PROCESSING row must not be reclaimed")
	}
	if _, ok := byID["dead-1"]; ok {
		t.Fatal("retry-limit-exceeded row must not be claimed")
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if dead := fake.find("dead-1"); dead == nil || dead.Status != "FAILED" {
		t.Fatalf("expired over-limit row should become FAILED, got %+v", dead)
	}
	if strings.Count(fake.lastQuery, "FOR UPDATE SKIP LOCKED") < 2 {
		t.Fatalf("expected FOR UPDATE SKIP LOCKED in both expired_ids and candidates CTEs: %s", fake.lastQuery)
	}
}

func TestMarkFailedAndDeferredGuardLeaseToken(t *testing.T) {
	store, fake := newFakeOutboxStore(t)
	now := time.Now()
	pubUpdated := now.Add(-30 * time.Second)
	procUpdated := now.Add(-10 * time.Second)
	matchUpdated := now.Add(-5 * time.Second)
	fake.rows = []*fakeOutboxRow{
		{ID: "pub-1", AggregateID: "agg-p", Status: "PUBLISHED", RetryCount: 1, UpdatedAt: pubUpdated, CreatedAt: now.Add(-time.Minute)},
		{ID: "proc-stale", AggregateID: "agg-1", Status: "PROCESSING", RetryCount: 0, UpdatedAt: procUpdated, CreatedAt: now.Add(-time.Minute)},
		{ID: "proc-fail", AggregateID: "agg-2", Status: "PROCESSING", RetryCount: 0, UpdatedAt: matchUpdated, CreatedAt: now.Add(-time.Minute)},
		{ID: "proc-defer", AggregateID: "agg-3", Status: "PROCESSING", RetryCount: 2, UpdatedAt: matchUpdated, CreatedAt: now.Add(-time.Minute)},
	}
	next := now.Add(time.Minute)

	if ok, err := store.MarkFailed(context.Background(), "pub-1", pubUpdated, "late", next); err != nil || ok {
		t.Fatalf("MarkFailed on PUBLISHED got (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := store.MarkFailed(context.Background(), "proc-stale", procUpdated.Add(-time.Second), "stale", next); err != nil || ok {
		t.Fatalf("MarkFailed on stale token got (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := store.MarkFailed(context.Background(), "proc-fail", matchUpdated, "boom", next); err != nil || !ok {
		t.Fatalf("MarkFailed matching got (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := store.MarkDeferred(context.Background(), "proc-defer", matchUpdated, "circuit open", next); err != nil || !ok {
		t.Fatalf("MarkDeferred matching got (%v, %v), want (true, nil)", ok, err)
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if f := fake.find("proc-fail"); f.Status != "PENDING" || f.RetryCount != 1 || f.LastError != "boom" {
		t.Fatalf("proc-fail unexpected: %+v", f)
	}
	if d := fake.find("proc-defer"); d.Status != "PENDING" || d.RetryCount != 2 || d.LastError != "circuit open" {
		t.Fatalf("proc-defer unexpected: %+v", d)
	}
}

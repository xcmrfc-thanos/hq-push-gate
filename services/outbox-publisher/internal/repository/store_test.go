package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTruncateReasonRespectsUTF8AndLimit(t *testing.T) {
	short := "boom"
	if got := truncateReason(short); got != short {
		t.Fatalf("short reason changed: %q", got)
	}
	long := strings.Repeat("中", 1000)
	got := truncateReason(long)
	if utf8.RuneCountInString(got) != 480 {
		t.Fatalf("expected 480 runes, got %d", utf8.RuneCountInString(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("truncated reason must remain valid UTF-8")
	}
}

// ---- 进程内 outbox 假数据库（database/sql/driver，零外部依赖） ----

type w3cOutboxRow struct {
	ID          string
	AggregateID string
	EventType   string
	EventKey    string
	Payload     string
	Status      string
	RetryCount  int
	LastError   string
	NextRetryAt time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	PublishedAt *time.Time
}

type w3cOutboxFake struct {
	mu        sync.Mutex
	rows      []*w3cOutboxRow
	lastQuery string
}

func (f *w3cOutboxFake) find(id string) *w3cOutboxRow {
	for _, r := range f.rows {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (f *w3cOutboxFake) update(id string, expected time.Time, guardStatus, guardVersion bool, mutate func(*w3cOutboxRow)) driver.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := f.find(id)
	if row == nil {
		return driver.RowsAffected(0)
	}
	if guardStatus && row.Status != "PROCESSING" {
		return driver.RowsAffected(0)
	}
	if guardVersion && !row.UpdatedAt.Equal(expected) {
		return driver.RowsAffected(0)
	}
	mutate(row)
	return driver.RowsAffected(1)
}

func (f *w3cOutboxFake) claim(limit, maxRetry int, query string) ([][]driver.Value, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastQuery = query
	now := time.Now()
	const staleWindow = 60 * time.Second
	eligible := func(r *w3cOutboxRow) bool {
		switch r.Status {
		case "PENDING":
			return !r.NextRetryAt.After(now)
		case "PROCESSING":
			return r.UpdatedAt.Before(now.Add(-staleWindow))
		default:
			return false
		}
	}
	// 与 SQL expired CTE 一致：超限的到期行置 FAILED（死信）。
	for _, r := range f.rows {
		if r.RetryCount >= maxRetry && eligible(r) {
			r.Status = "FAILED"
			if r.LastError == "" {
				r.LastError = "retry limit exceeded"
			}
		}
	}
	var candidates []*w3cOutboxRow
	for _, r := range f.rows {
		if r.RetryCount >= maxRetry || !eligible(r) {
			continue
		}
		blocked := false
		for _, o := range f.rows {
			if o == r || o.AggregateID != r.AggregateID {
				continue
			}
			if o.Status != "PENDING" && o.Status != "PROCESSING" {
				continue
			}
			if o.CreatedAt.Before(r.CreatedAt) ||
				(o.CreatedAt.Equal(r.CreatedAt) && o.ID < r.ID) {
				blocked = true
				break
			}
		}
		if !blocked {
			candidates = append(candidates, r)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
		}
		return candidates[i].ID < candidates[j].ID
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	// 仅当 SQL 保留了 PROCESSING 回收时 retry_count+1 的 CASE 才递增，
	// 防止源码回归丢失该片段而测试仍误通过。
	incrementReclaim := strings.Contains(query, "CASE WHEN o.status = 'PROCESSING' THEN 1 ELSE 0 END")
	out := make([][]driver.Value, 0, len(candidates))
	for _, r := range candidates {
		wasProcessing := r.Status == "PROCESSING"
		r.Status = "PROCESSING"
		if incrementReclaim && wasProcessing {
			r.RetryCount++
		}
		r.UpdatedAt = now
		var lastErr driver.Value
		if r.LastError != "" {
			lastErr = r.LastError
		}
		out = append(out, []driver.Value{
			r.ID, r.AggregateID, r.EventType, r.EventKey, r.Payload,
			int64(r.RetryCount), lastErr, r.UpdatedAt,
		})
	}
	return out, nil
}

type w3cConnector struct{ fake *w3cOutboxFake }

func (c w3cConnector) Connect(context.Context) (driver.Conn, error) {
	return &w3cConn{fake: c.fake}, nil
}

func (c w3cConnector) Driver() driver.Driver { return w3cDriver{} }

type w3cDriver struct{}

func (w3cDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("not implemented")
}

type w3cConn struct{ fake *w3cOutboxFake }

func (c *w3cConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare unsupported")
}
func (c *w3cConn) Close() error              { return nil }
func (c *w3cConn) Begin() (driver.Tx, error) { return nil, errors.New("tx unsupported") }

func (c *w3cConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(query, "WITH expired AS") {
		return nil, fmt.Errorf("unexpected query in outbox fake: %s", query)
	}
	limit := int(args[0].Value.(int64))
	maxRetry := int(args[1].Value.(int64))
	data, err := c.fake.claim(limit, maxRetry, query)
	if err != nil {
		return nil, err
	}
	return &w3cRows{
		cols: []string{"id", "aggregate_id", "event_type", "event_key", "payload", "retry_count", "last_error", "updated_at"},
		data: data,
	}, nil
}

func (c *w3cConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.fake.mu.Lock()
	c.fake.lastQuery = query
	c.fake.mu.Unlock()
	guardStatus := strings.Contains(query, "status='PROCESSING'")
	guardVersion := strings.Contains(query, "updated_at=$2")
	switch {
	case strings.Contains(query, "SET status='PUBLISHED'"):
		id := args[0].Value.(string)
		expected := args[1].Value.(time.Time)
		return c.fake.update(id, expected, guardStatus, guardVersion, func(r *w3cOutboxRow) {
			r.Status = "PUBLISHED"
			now := time.Now()
			r.PublishedAt = &now
		}), nil
	case strings.Contains(query, "SET status='PENDING'"):
		id := args[0].Value.(string)
		expected := args[1].Value.(time.Time)
		next := args[2].Value.(time.Time)
		reason := args[3].Value.(string)
		incrementRetry := strings.Contains(query, "retry_count=retry_count+1")
		return c.fake.update(id, expected, guardStatus, guardVersion, func(r *w3cOutboxRow) {
			r.Status = "PENDING"
			if incrementRetry {
				r.RetryCount++
			}
			r.NextRetryAt = next
			r.LastError = reason
		}), nil
	case strings.Contains(query, "SET status='FAILED'"):
		id := args[0].Value.(string)
		expected := args[1].Value.(time.Time)
		reason := args[2].Value.(string)
		return c.fake.update(id, expected, guardStatus, guardVersion, func(r *w3cOutboxRow) {
			r.Status = "FAILED"
			r.LastError = reason
		}), nil
	case strings.Contains(query, "DELETE FROM outbox_event"):
		return driver.RowsAffected(0), nil
	default:
		return nil, fmt.Errorf("unexpected exec in outbox fake: %s", query)
	}
}

type w3cRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *w3cRows) Columns() []string { return r.cols }
func (r *w3cRows) Close() error      { return nil }
func (r *w3cRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func newW3COutboxStore(t *testing.T) (*Store, *w3cOutboxFake) {
	t.Helper()
	fake := &w3cOutboxFake{}
	db := sql.OpenDB(w3cConnector{fake: fake})
	t.Cleanup(func() { _ = db.Close() })
	return &Store{db: db}, fake
}

func TestClaimPendingReclaimsTimedOutProcessingWithRetryIncrement(t *testing.T) {
	store, fake := newW3COutboxStore(t)
	now := time.Now()
	fake.rows = []*w3cOutboxRow{
		{
			ID: "timeout-1", AggregateID: "agg-1", EventType: "RULE_UPSERT", EventKey: "rule:1:v1",
			Payload: "{}", Status: "PROCESSING", RetryCount: 1,
			CreatedAt: now.Add(-5 * time.Minute), UpdatedAt: now.Add(-90 * time.Second),
		},
		{
			ID: "fresh-1", AggregateID: "agg-2", EventType: "RULE_UPSERT", EventKey: "rule:2:v1",
			Payload: "{}", Status: "PROCESSING", RetryCount: 1,
			CreatedAt: now.Add(-4 * time.Minute), UpdatedAt: now.Add(-10 * time.Second),
		},
		{
			ID: "pending-1", AggregateID: "agg-3", EventType: "RULE_UPSERT", EventKey: "rule:3:v1",
			Payload: "{}", Status: "PENDING", RetryCount: 0, NextRetryAt: now.Add(-time.Second),
			CreatedAt: now.Add(-3 * time.Minute), UpdatedAt: now.Add(-3 * time.Minute),
		},
		{
			ID: "dead-1", AggregateID: "agg-4", EventType: "RULE_DELETE", EventKey: "rule:4:v2",
			Payload: "{}", Status: "PROCESSING", RetryCount: 3,
			CreatedAt: now.Add(-2 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute),
		},
	}

	rows, err := store.ClaimPending(context.Background(), 10, 3)
	if err != nil {
		t.Fatalf("ClaimPending: %v", err)
	}
	byID := make(map[string]*OutboxRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	reclaimed, ok := byID["timeout-1"]
	if !ok {
		t.Fatalf("timed out PROCESSING row not reclaimed, got %v", byID)
	}
	if reclaimed.RetryCount != 2 {
		t.Fatalf("reclaimed timeout retry_count=%d, want 2 (incremented)", reclaimed.RetryCount)
	}
	pending, ok := byID["pending-1"]
	if !ok {
		t.Fatalf("due PENDING row not claimed, got %v", byID)
	}
	if pending.RetryCount != 0 {
		t.Fatalf("PENDING claim retry_count=%d, want 0", pending.RetryCount)
	}
	if _, ok := byID["fresh-1"]; ok {
		t.Fatal("fresh PROCESSING row must not be reclaimed")
	}
	if _, ok := byID["dead-1"]; ok {
		t.Fatal("retry-limit-exceeded row must not be claimed")
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fresh := fake.find("fresh-1"); fresh == nil || fresh.Status != "PROCESSING" || fresh.RetryCount != 1 {
		t.Fatalf("fresh PROCESSING row mutated: %+v", fresh)
	}
	if dead := fake.find("dead-1"); dead == nil || dead.Status != "FAILED" {
		t.Fatalf("expired over-limit row should become FAILED, got %+v", dead)
	}
	if !strings.Contains(fake.lastQuery, "INTERVAL '60 seconds'") {
		t.Fatalf("ClaimPending timeout window missing 60s guard: %s", fake.lastQuery)
	}
}

func TestMarkFailedDoesNotOverwritePublishedOrStaleVersion(t *testing.T) {
	store, fake := newW3COutboxStore(t)
	now := time.Now()

	pubUpdated := now.Add(-30 * time.Second)
	procUpdated := now.Add(-10 * time.Second)
	matchUpdated := now.Add(-5 * time.Second)
	fake.rows = []*w3cOutboxRow{
		{
			ID: "pub-1", AggregateID: "agg-p", Status: "PUBLISHED", RetryCount: 1,
			UpdatedAt: pubUpdated, CreatedAt: now.Add(-time.Minute),
		},
		{
			ID: "proc-1", AggregateID: "agg-1", Status: "PROCESSING", RetryCount: 0,
			UpdatedAt: procUpdated, CreatedAt: now.Add(-time.Minute),
		},
		{
			ID: "proc-2", AggregateID: "agg-2", Status: "PROCESSING", RetryCount: 0,
			UpdatedAt: matchUpdated, CreatedAt: now.Add(-time.Minute),
		},
	}
	next := now.Add(time.Minute)

	// 状态不匹配：PUBLISHED 行即便 updated_at 一致也不允许被 MarkFailed 覆盖。
	updated, err := store.MarkFailed(context.Background(), "pub-1", pubUpdated, "late failure", next)
	if err != nil {
		t.Fatalf("MarkFailed published: %v", err)
	}
	if updated {
		t.Fatal("MarkFailed must not update PUBLISHED row")
	}
	fake.mu.Lock()
	pub := fake.find("pub-1")
	if pub.Status != "PUBLISHED" || pub.RetryCount != 1 || pub.LastError != "" || pub.NextRetryAt != (time.Time{}) {
		fake.mu.Unlock()
		t.Fatalf("PUBLISHED row mutated by stale MarkFailed: %+v", pub)
	}
	fake.mu.Unlock()

	// 版本（updated_at）不匹配：PROCESSING 行也不得被旧 token 覆盖。
	updated, err = store.MarkFailed(context.Background(), "proc-1", procUpdated.Add(-time.Second), "stale token", next)
	if err != nil {
		t.Fatalf("MarkFailed stale: %v", err)
	}
	if updated {
		t.Fatal("MarkFailed must reject stale updated_at token")
	}
	fake.mu.Lock()
	proc := fake.find("proc-1")
	if proc.Status != "PROCESSING" || proc.RetryCount != 0 || proc.LastError != "" || !proc.UpdatedAt.Equal(procUpdated) {
		fake.mu.Unlock()
		t.Fatalf("stale MarkFailed mutated PROCESSING row: %+v", proc)
	}
	fake.mu.Unlock()

	// 状态与版本均匹配：正常转 PENDING 并累计重试次数。
	updated, err = store.MarkFailed(context.Background(), "proc-2", matchUpdated, "boom", next)
	if err != nil {
		t.Fatalf("MarkFailed matching: %v", err)
	}
	if !updated {
		t.Fatal("MarkFailed with matching lease token should succeed")
	}
	fake.mu.Lock()
	matched := fake.find("proc-2")
	defer fake.mu.Unlock()
	if matched.Status != "PENDING" || matched.RetryCount != 1 || matched.LastError != "boom" || !matched.NextRetryAt.Equal(next) {
		t.Fatalf("matching MarkFailed result unexpected: %+v", matched)
	}
}

func TestMarkDeferredReleasesWithoutIncrementingRetryCountAndGuardsLease(t *testing.T) {
	store, fake := newW3COutboxStore(t)
	now := time.Now()
	matchUpdated := now.Add(-5 * time.Second)
	fake.rows = []*w3cOutboxRow{
		{
			ID: "proc-1", AggregateID: "agg-1", Status: "PROCESSING", RetryCount: 2,
			UpdatedAt: matchUpdated, CreatedAt: now.Add(-time.Minute),
		},
		{
			ID: "pub-1", AggregateID: "agg-p", Status: "PUBLISHED", RetryCount: 1,
			UpdatedAt: matchUpdated, CreatedAt: now.Add(-time.Minute),
		},
		{
			ID: "proc-stale", AggregateID: "agg-2", Status: "PROCESSING", RetryCount: 1,
			UpdatedAt: now.Add(-30 * time.Second), CreatedAt: now.Add(-time.Minute),
		},
	}
	next := now.Add(10 * time.Second)

	// 状态与租约 token 均匹配：释放回 PENDING，延迟调度，retry_count 保持不变。
	updated, err := store.MarkDeferred(context.Background(), "proc-1", matchUpdated, "resilience: circuit open", next)
	if err != nil {
		t.Fatalf("MarkDeferred matching: %v", err)
	}
	if !updated {
		t.Fatal("MarkDeferred with matching lease token should succeed")
	}
	fake.mu.Lock()
	proc := fake.find("proc-1")
	if proc.Status != "PENDING" || proc.RetryCount != 2 || proc.LastError != "resilience: circuit open" || !proc.NextRetryAt.Equal(next) {
		fake.mu.Unlock()
		t.Fatalf("deferred row unexpected: %+v", proc)
	}
	fake.mu.Unlock()

	// 非 PROCESSING 行不得被覆盖。
	updated, err = store.MarkDeferred(context.Background(), "pub-1", matchUpdated, "late open", next)
	if err != nil {
		t.Fatalf("MarkDeferred published: %v", err)
	}
	if updated {
		t.Fatal("MarkDeferred must not update PUBLISHED row")
	}
	fake.mu.Lock()
	pub := fake.find("pub-1")
	if pub.Status != "PUBLISHED" || pub.RetryCount != 1 || pub.LastError != "" {
		fake.mu.Unlock()
		t.Fatalf("PUBLISHED row mutated by MarkDeferred: %+v", pub)
	}
	fake.mu.Unlock()

	// updated_at token 不匹配：旧租约回写必须丢弃。
	updated, err = store.MarkDeferred(context.Background(), "proc-stale", matchUpdated, "stale token", next)
	if err != nil {
		t.Fatalf("MarkDeferred stale: %v", err)
	}
	if updated {
		t.Fatal("MarkDeferred must reject stale updated_at token")
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	stale := fake.find("proc-stale")
	if stale.Status != "PROCESSING" || stale.RetryCount != 1 || stale.LastError != "" {
		t.Fatalf("stale MarkDeferred mutated PROCESSING row: %+v", stale)
	}
}

package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

type epTestConnector struct {
	mu      sync.Mutex
	queries []string
	execs   []string
	secret  string
}

func (c *epTestConnector) Connect(context.Context) (driver.Conn, error) {
	return &epTestConn{c: c}, nil
}
func (c *epTestConnector) Driver() driver.Driver { return epTestDriver{} }

type epTestDriver struct{}

func (epTestDriver) Open(string) (driver.Conn, error) { return &epTestConn{c: &epTestConnector{}}, nil }

type epTestConn struct{ c *epTestConnector }

func (*epTestConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*epTestConn) Close() error                        { return nil }
func (c *epTestConn) Begin() (driver.Tx, error)         { return &epTestTx{}, nil }

type epTestTx struct{}

func (*epTestTx) Commit() error   { return nil }
func (*epTestTx) Rollback() error { return nil }

func (c *epTestConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.c.mu.Lock()
	c.c.queries = append(c.c.queries, query)
	sec := c.c.secret
	c.c.mu.Unlock()

	switch {
	case strings.Contains(query, "UPDATE user_webhook_endpoint") && strings.Contains(query, "RETURNING consecutive_failures"):
		return &epTestRows{cols: []string{"consecutive_failures"}, rows: [][]driver.Value{{int64(10)}}}, nil
	case strings.Contains(query, "INSERT INTO alert_record"):
		return &epTestRows{cols: []string{"cursor_id"}, rows: [][]driver.Value{{int64(42)}}}, nil
	default:
		lastErr := time.Date(2026, 12, 15, 22, 0, 0, 0, time.UTC)
		return &epTestRows{
			cols: []string{"id", "user_id", "name", "endpoint_type", "url", "secret",
				"template_body", "trading_hours_only", "quiet_hours_json", "batch_window_sec",
				"health_status", "consecutive_failures", "last_error_at"},
			rows: [][]driver.Value{{
				"ep-1", "u-1", "n", "feishu", "https://open.feishu.cn/hook/a", sec,
				"{{symbol}}", true, `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`,
				int64(10), "degraded", int64(10), lastErr,
			}},
		}, nil
	}
}

func (c *epTestConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.c.mu.Lock()
	c.c.execs = append(c.c.execs, query)
	c.c.mu.Unlock()
	return driver.RowsAffected(1), nil
}

type epTestRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *epTestRows) Columns() []string { return r.cols }
func (r *epTestRows) Close() error      { return nil }
func (r *epTestRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestWebhookEndpointsByUserNativeBoolJSONBAndStrictCiphertext(t *testing.T) {
	ring := vipTestRing(t)
	encSecret, err := ring.Encrypt("hook-secret-1")
	if err != nil {
		t.Fatalf("encrypt secret: %v", err)
	}
	conn := &epTestConnector{secret: encSecret}
	db := sql.OpenDB(conn)
	defer func() { _ = db.Close() }()
	s := &PGStore{db: db, ring: ring}

	rows, err := s.WebhookEndpointsByUser(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("WebhookEndpointsByUser error: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("want 1 endpoint, got %d", len(rows))
	}
	ep := rows[0]
	if !ep.TradingHoursOnly || ep.Secret != "hook-secret-1" || ep.BatchWindowSec != 10 ||
		ep.QuietHoursJSON != `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}` {
		t.Fatalf("unexpected endpoint row: %+v", ep)
	}
	if !strings.Contains(conn.queries[0], "enabled = TRUE") ||
		!strings.Contains(conn.queries[0], "COALESCE(quiet_hours_json::text, '')") {
		t.Fatalf("query must use PG18 native BOOLEAN and JSONB cast: %s", conn.queries[0])
	}

	// D2 零明文回退：明文 secret 必须被 fail-closed 跳过。
	conn.mu.Lock()
	conn.secret = "legacy-plaintext-secret"
	conn.mu.Unlock()
	rows, err = s.WebhookEndpointsByUser(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("plaintext endpoint query error: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("plaintext secret endpoint must be skipped fail-closed, got %+v", rows)
	}
}

func TestRecordEndpointHealthUsesAtomicReturningAndInsertUsesSingleRTT(t *testing.T) {
	conn := &epTestConnector{}
	db := sql.OpenDB(conn)
	defer func() { _ = db.Close() }()
	s := &PGStore{db: db}

	if err := s.RecordEndpointSuccess(context.Background(), "ep-1"); err != nil {
		t.Fatalf("RecordEndpointSuccess error: %v", err)
	}
	streak, err := s.RecordEndpointFailure(context.Background(), "ep-1", 10)
	if err != nil {
		t.Fatalf("RecordEndpointFailure error: %v", err)
	}
	if streak != 10 {
		t.Fatalf("streak = %d, want 10", streak)
	}
	if len(conn.execs) != 1 || !strings.Contains(conn.execs[0], "health_status = 'healthy'") {
		t.Fatalf("success SQL missing heal fields: %v", conn.execs)
	}
	if len(conn.queries) != 1 || !strings.Contains(conn.queries[0], "consecutive_failures = consecutive_failures + 1") ||
		!strings.Contains(conn.queries[0], "RETURNING consecutive_failures") {
		t.Fatalf("failure SQL must atomically increment and RETURNING: %v", conn.queries)
	}

	rec := &domain.AlertRecord{
		DeliveryID: "d-1", EventID: "e-1", RuleID: "r-1", UserID: "u-1",
		Market: "A_SHARE", Symbol: "600000", Title: "t", TriggerAt: time.Now(),
	}
	n, err := s.InsertAlertRecords(context.Background(), []*domain.AlertRecord{rec})
	if err != nil || n != 1 || rec.CursorID != 42 {
		t.Fatalf("InsertAlertRecords single-RTT failed: n=%d cursor=%d err=%v", n, rec.CursorID, err)
	}
	if !strings.Contains(conn.queries[1], "nextval('alert_record_cursor_seq')") ||
		!strings.Contains(conn.queries[1], "RETURNING cursor_id") {
		t.Fatalf("insert SQL must use single-RTT nextval RETURNING: %s", conn.queries[1])
	}
}

func TestDeliveryStatsUsesResilienceExecutor(t *testing.T) {
	conn := &epTestConnector{}
	db := sql.OpenDB(conn)
	defer func() { _ = db.Close() }()
	breaker := resilience.NewBreaker("test_pg", resilience.Config{MaxFailures: 1, OpenTimeout: time.Minute}, nil)
	_ = breaker.Do(context.Background(), func(context.Context) error { return errors.New("boom") })
	s := (&PGStore{db: db}).WithBreaker(breaker)

	if _, err := s.DeliveryStats(context.Background()); !errors.Is(err, resilience.ErrOpen) {
		t.Fatalf("DeliveryStats must honor resilience.Executor breaker, got err=%v", err)
	}
}

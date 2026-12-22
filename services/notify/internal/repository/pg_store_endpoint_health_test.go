package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type epTestConnector struct {
	mu      sync.Mutex
	queries []string
	execs   []string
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
func (*epTestConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c *epTestConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.c.mu.Lock()
	c.c.queries = append(c.c.queries, query)
	c.c.mu.Unlock()
	lastErr := time.Date(2026, 12, 15, 22, 0, 0, 0, time.UTC)
	return &epTestRows{
		cols: []string{"id", "user_id", "name", "endpoint_type", "url", "secret",
			"template_body", "trading_hours_only", "quiet_hours_json", "batch_window_sec",
			"health_status", "consecutive_failures", "last_error_at"},
		rows: [][]driver.Value{{
			"ep-1", "u-1", "n", "feishu", "https://open.feishu.cn/hook/a", "sk",
			"{{symbol}}", int64(0), `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`,
			int64(10), "degraded", int64(10), lastErr,
		}},
	}, nil
}

func (c *epTestConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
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

func TestWebhookEndpointsByUserReadsV6Fields(t *testing.T) {
	conn := &epTestConnector{}
	db := sql.OpenDB(conn)
	defer func() { _ = db.Close() }()
	s := &PGStore{db: db}
	rows, err := s.WebhookEndpointsByUser(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("WebhookEndpointsByUser error: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("want 1 endpoint, got %d", len(rows))
	}
	ep := rows[0]
	if ep.QuietHoursJSON != `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}` ||
		ep.BatchWindowSec != 10 || ep.HealthStatus != "degraded" ||
		ep.ConsecutiveFailures != 10 || ep.LastErrorAt.IsZero() {
		t.Fatalf("V6 endpoint fields not scanned: %+v", ep)
	}
	if len(conn.queries) != 1 || !strings.Contains(conn.queries[0], "COALESCE(quiet_hours_json") ||
		!strings.Contains(conn.queries[0], "COALESCE(batch_window_sec") {
		t.Fatalf("endpoint query must read V6 columns with COALESCE: %v", conn.queries)
	}
}

func TestRecordEndpointHealthUpdatesV6Columns(t *testing.T) {
	conn := &epTestConnector{}
	db := sql.OpenDB(conn)
	defer func() { _ = db.Close() }()
	s := &PGStore{db: db}

	if err := s.RecordEndpointSuccess(context.Background(), "ep-1"); err != nil {
		t.Fatalf("RecordEndpointSuccess error: %v", err)
	}
	if err := s.RecordEndpointFailure(context.Background(), "ep-1", 10, true); err != nil {
		t.Fatalf("RecordEndpointFailure degraded error: %v", err)
	}
	if err := s.RecordEndpointFailure(context.Background(), "ep-1", 2, false); err != nil {
		t.Fatalf("RecordEndpointFailure error: %v", err)
	}
	if len(conn.execs) != 3 {
		t.Fatalf("want 3 update statements, got %v", conn.execs)
	}
	if !strings.Contains(conn.execs[0], "health_status = 'healthy'") ||
		!strings.Contains(conn.execs[0], "consecutive_failures = 0") {
		t.Fatalf("success SQL missing heal fields: %s", conn.execs[0])
	}
	if !strings.Contains(conn.execs[1], "health_status = 'degraded'") ||
		!strings.Contains(conn.execs[1], "last_error_at = NOW()") {
		t.Fatalf("degraded SQL missing fields: %s", conn.execs[1])
	}
	if strings.Contains(conn.execs[2], "health_status") || !strings.Contains(conn.execs[2], "consecutive_failures") {
		t.Fatalf("non-degraded failure SQL wrong: %s", conn.execs[2])
	}
}

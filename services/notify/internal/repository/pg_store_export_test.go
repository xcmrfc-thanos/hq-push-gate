package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

type exportTestDriver struct{}

func (exportTestDriver) Open(string) (driver.Conn, error) { return exportTestConn{}, nil }

type exportTestConnector struct{}

func (exportTestConnector) Connect(context.Context) (driver.Conn, error) {
	return exportTestConn{}, nil
}
func (exportTestConnector) Driver() driver.Driver { return exportTestDriver{} }

type exportTestConn struct{}

func (exportTestConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (exportTestConn) Close() error                        { return nil }
func (exportTestConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (exportTestConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "FROM notify_send_log") {
		now := time.Now().UTC()
		return &exportTestRows{
			cols: []string{"id", "rule_id", "event_id", "channel", "provider", "recipient",
				"provider_msg_id", "status", "error", "created_at"},
			rows: [][]driver.Value{{
				"log-1", "rule-1", "evt-1", "feishu", "feishu",
				"https://open.feishu.cn/hook/a|super-secret-key", "ok", "SENT", "", now,
			}},
		}, nil
	}
	if strings.Contains(query, "FROM alert_record") {
		return &exportTestRows{
			cols: []string{"delivery_id", "event_id", "rule_id", "market", "symbol", "title",
				"trigger_at", "status", "cursor_id"},
			rows: [][]driver.Value{},
		}, nil
	}
	return &exportTestRows{}, nil
}

type exportTestRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *exportTestRows) Columns() []string { return r.cols }
func (r *exportTestRows) Close() error      { return nil }
func (r *exportTestRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestExportUserDataStripsRecipientSecret(t *testing.T) {
	db := sql.OpenDB(exportTestConnector{})
	defer func() { _ = db.Close() }()
	s := &PGStore{db: db}
	out, err := s.ExportUserData(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("ExportUserData error: %v", err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal export: %v", err)
	}
	if strings.Contains(string(raw), "super-secret-key") {
		t.Fatalf("export leaked plaintext secret: %s", raw)
	}
	logs, ok := out["notify_send_logs"].([]map[string]any)
	if !ok || len(logs) != 1 {
		t.Fatalf("unexpected notify_send_logs: %#v", out["notify_send_logs"])
	}
	if got := logs[0]["recipient"]; got != "https://open.feishu.cn/hook/a" {
		t.Fatalf("exported recipient = %v, want sanitized url", got)
	}
}

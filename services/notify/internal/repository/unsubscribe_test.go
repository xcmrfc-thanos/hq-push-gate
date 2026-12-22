package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"sync"
	"testing"
)

type notifyTestDriver struct{}

func (notifyTestDriver) Open(string) (driver.Conn, error) { return &notifyTestConn{}, nil }

type notifyTestConnector struct{}

func (notifyTestConnector) Connect(context.Context) (driver.Conn, error) {
	return &notifyTestConn{}, nil
}
func (notifyTestConnector) Driver() driver.Driver { return notifyTestDriver{} }

type notifyTestConn struct{}

func (*notifyTestConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*notifyTestConn) Close() error                        { return nil }
func (*notifyTestConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

var (
	notifyQueriesMu sync.Mutex
	notifyQueries   []string
)

func (*notifyTestConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	notifyQueriesMu.Lock()
	notifyQueries = append(notifyQueries, query)
	notifyQueriesMu.Unlock()
	switch {
	case strings.Contains(query, `SELECT id::text FROM "user"`):
		return &notifyTestRows{cols: []string{"id"}, rows: [][]driver.Value{{"u-1"}}}, nil
	case strings.Contains(query, "UPDATE alert_rule SET status = 0, version = version + 1"):
		return &notifyTestRows{
			cols: []string{"id", "user_id", "market", "symbol", "status", "version", "rule_type", "condition", "cooldown_sec"},
			rows: [][]driver.Value{{
				"rule-1", "u-1", "A_SHARE", "600000", int64(0), int64(8),
				"PRICE_ABOVE", `{"price":10}`, int64(60),
			}},
		}, nil
	case strings.Contains(query, "FROM alert_rule WHERE id = $1"):
		return &notifyTestRows{
			cols: []string{"id", "user_id", "market", "symbol", "status", "version", "channel_prefer", "endpoint_ids_json", "condition"},
			rows: [][]driver.Value{{
				"rule-1", "u-1", "A_SHARE", "600000", int64(1), int64(3), "sms", "[]", `{"once":true}`,
			}},
		}, nil
	}
	return &notifyTestRows{}, nil
}

type notifyTestRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *notifyTestRows) Columns() []string { return r.cols }
func (r *notifyTestRows) Close() error      { return nil }
func (r *notifyTestRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestUnsubscribeByEmailBumpsVersionAndReturnsNewVersion(t *testing.T) {
	notifyQueriesMu.Lock()
	notifyQueries = nil
	notifyQueriesMu.Unlock()
	db := sql.OpenDB(notifyTestConnector{})
	defer func() { _ = db.Close() }()
	s := &PGStore{db: db}
	res, err := s.UnsubscribeByEmail(context.Background(), "u@example.com")
	if err != nil {
		t.Fatalf("UnsubscribeByEmail error: %v", err)
	}
	if res.UserID != "u-1" || len(res.Rules) != 1 {
		t.Fatalf("unexpected unsub result: %+v", res)
	}
	rule := res.Rules[0]
	if rule.Version != 8 || rule.Status != 0 {
		t.Fatalf("rule must return post-update status=0 version=8, got %+v", rule)
	}
	notifyQueriesMu.Lock()
	queries := append([]string(nil), notifyQueries...)
	notifyQueriesMu.Unlock()
	updateSQL := ""
	for _, q := range queries {
		if strings.Contains(q, "UPDATE alert_rule") {
			updateSQL = q
		}
	}
	if updateSQL == "" {
		t.Fatalf("no update query executed: %v", queries)
	}
	if !strings.Contains(updateSQL, "SET status = 0, version = version + 1") ||
		!strings.Contains(updateSQL, "RETURNING") {
		t.Fatalf("unsubscribe SQL must atomically bump version and RETURNING: %s", updateSQL)
	}
}

func TestAlertStoreRuleByIDPopulatesOnce(t *testing.T) {
	db := sql.OpenDB(notifyTestConnector{})
	defer func() { _ = db.Close() }()
	store := &alertStore{m: &PGStore{db: db}}
	row, err := store.RuleByID(context.Background(), "rule-1")
	if err != nil {
		t.Fatalf("RuleByID error: %v", err)
	}
	if row == nil || !row.Once {
		t.Fatalf("RuleByID must populate RuleRow.Once from condition JSON, got %+v", row)
	}
}

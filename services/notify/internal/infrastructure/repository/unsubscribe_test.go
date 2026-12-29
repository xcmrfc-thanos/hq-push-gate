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

type notifyTestState struct {
	mu        sync.Mutex
	queries   []string
	execs     []string
	committed bool
}

type notifyTestConnector struct{ st *notifyTestState }

func (c notifyTestConnector) Connect(context.Context) (driver.Conn, error) {
	return &notifyTestConn{st: c.st}, nil
}
func (c notifyTestConnector) Driver() driver.Driver { return notifyTestDriver{} }

type notifyTestDriver struct{}

func (notifyTestDriver) Open(string) (driver.Conn, error) {
	return &notifyTestConn{st: &notifyTestState{}}, nil
}

type notifyTestConn struct{ st *notifyTestState }

func (*notifyTestConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*notifyTestConn) Close() error                        { return nil }
func (c *notifyTestConn) Begin() (driver.Tx, error)         { return &notifyTestTx{st: c.st}, nil }

type notifyTestTx struct{ st *notifyTestState }

func (t *notifyTestTx) Commit() error {
	t.st.mu.Lock()
	t.st.committed = true
	t.st.mu.Unlock()
	return nil
}
func (*notifyTestTx) Rollback() error { return nil }

func (c *notifyTestConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.st.mu.Lock()
	c.st.execs = append(c.st.execs, query)
	c.st.mu.Unlock()
	return driver.RowsAffected(1), nil
}

func (c *notifyTestConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.st.mu.Lock()
	c.st.queries = append(c.st.queries, query)
	c.st.mu.Unlock()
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

func TestUnsubscribeByEmailInsertsOutboxRuleDeleteInSameTx(t *testing.T) {
	st := &notifyTestState{}
	db := sql.OpenDB(notifyTestConnector{st: st})
	defer func() { _ = db.Close() }()
	s := &PGStore{db: db}

	res, err := s.UnsubscribeByEmail(context.Background(), "u@example.com")
	if err != nil {
		t.Fatalf("UnsubscribeByEmail error: %v", err)
	}
	if res.UserID != "u-1" || len(res.Rules) != 1 || res.Rules[0].Version != 8 || res.Rules[0].Status != 0 {
		t.Fatalf("unexpected unsub result: %+v", res)
	}
	if !st.committed {
		t.Fatal("UnsubscribeByEmail must commit transaction")
	}
	foundOutbox := false
	for _, ex := range st.execs {
		if strings.Contains(ex, "INSERT INTO outbox_event") && strings.Contains(ex, "RULE_DELETE") {
			foundOutbox = true
		}
	}
	if !foundOutbox {
		t.Fatalf("UnsubscribeByEmail must insert RULE_DELETE into outbox_event in same tx: %v", st.execs)
	}
}

func TestAlertStoreRuleByIDPopulatesOnce(t *testing.T) {
	st := &notifyTestState{}
	db := sql.OpenDB(notifyTestConnector{st: st})
	defer func() { _ = db.Close() }()
	store := NewAlertStore(&PGStore{db: db})
	row, err := store.RuleByID(context.Background(), "rule-1")
	if err != nil {
		t.Fatalf("RuleByID error: %v", err)
	}
	if row == nil || !row.Once {
		t.Fatalf("RuleByID must populate RuleRow.Once from condition JSON, got %+v", row)
	}
}

package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"testing"

	"github.com/hqpush/gate/packages/secretx"
)

const (
	vipCrossLangTestKeyHex = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	vipCrossLangPlaintext  = "sk-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	vipCrossLangJavaVector = "v1:k1:AAECAwQFBgcICQoLNGn7eqSEo3rsIPbq0IgZDOK35lWRGj4dWQaE5HwIYdNgcc-dzqBz-RXFHozp5klZjzgB7Du3wrte9kt4eYKUj5Fdp9k-cryjtVj1fY4zIviAyg8"
)

type vipTestConnector struct {
	vipRow []driver.Value
	devRow []driver.Value
	lastQ  *string
}

func (c vipTestConnector) Connect(context.Context) (driver.Conn, error) {
	return &vipTestConn{vipRow: c.vipRow, devRow: c.devRow, lastQ: c.lastQ}, nil
}
func (c vipTestConnector) Driver() driver.Driver { return vipTestDriver{} }

type vipTestDriver struct{}

func (vipTestDriver) Open(string) (driver.Conn, error) { return &vipTestConn{}, nil }

type vipTestConn struct {
	vipRow []driver.Value
	devRow []driver.Value
	lastQ  *string
}

func (*vipTestConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*vipTestConn) Close() error                        { return nil }
func (*vipTestConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c *vipTestConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if c.lastQ != nil {
		*c.lastQ = query
	}
	if strings.Contains(query, "FROM user_vip") {
		cols := []string{"plan_type", "allow_sms", "channel_default", "quiet_hours_json", "daily_push_limit"}
		rows := [][]driver.Value{}
		if c.vipRow != nil {
			rows = append(rows, c.vipRow)
		}
		return &vipTestRows{cols: cols, rows: rows}, nil
	}
	if strings.Contains(query, "FROM api_developer_config") {
		cols := []string{"access_key", "push_mode", "app_secret"}
		rows := [][]driver.Value{}
		if c.devRow != nil {
			rows = append(rows, c.devRow)
		}
		return &vipTestRows{cols: cols, rows: rows}, nil
	}
	return &vipTestRows{cols: []string{"col"}}, nil
}

type vipTestRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *vipTestRows) Columns() []string { return r.cols }
func (r *vipTestRows) Close() error      { return nil }
func (r *vipTestRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func vipTestRing(t *testing.T) *secretx.KeyRing {
	t.Helper()
	r, err := secretx.LoadKeysWithMap(map[string]string{"HQ_MASTER_KEYS": "k1=" + vipCrossLangTestKeyHex})
	if err != nil {
		t.Fatalf("load fixed test key: %v", err)
	}
	return r
}

func TestVipByIDNativeBooleanJSONBAndNoDeletedWebhookColumns(t *testing.T) {
	var q string
	db := sql.OpenDB(vipTestConnector{
		vipRow: []driver.Value{"vip1", true, "sms", `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`, int64(100)},
		lastQ:  &q,
	})
	defer func() { _ = db.Close() }()
	s := &PGStore{db: db}

	got, err := s.VipByID(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("VipByID error: %v", err)
	}
	if got == nil || !got.AllowSMS || got.ChannelDefault != "sms" || got.DailyPushLimit != 100 ||
		got.QuietHoursJSON != `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}` {
		t.Fatalf("unexpected VipRow: %+v", got)
	}
	if strings.Contains(q, "dingtalk_webhook") || strings.Contains(q, "feishu_webhook") {
		t.Fatalf("user_vip query must not select deleted webhook columns: %s", q)
	}
	if !strings.Contains(q, "COALESCE(quiet_hours_json::text, '')") {
		t.Fatalf("user_vip query must cast JSONB quiet_hours_json::text: %s", q)
	}
}

func TestVipByIDNoRowReturnsNil(t *testing.T) {
	db := sql.OpenDB(vipTestConnector{})
	defer func() { _ = db.Close() }()
	s := &PGStore{db: db}
	got, err := s.VipByID(context.Background(), "u-none")
	if err != nil || got != nil {
		t.Fatalf("missing user_vip row must return nil,nil, got %+v %v", got, err)
	}
}

func TestDeveloperByUserStrictCiphertextAndKeepsAccessKey(t *testing.T) {
	ring := vipTestRing(t)
	var q string
	db := sql.OpenDB(vipTestConnector{
		devRow: []driver.Value{"ak-123", "webhook", vipCrossLangJavaVector},
		lastQ:  &q,
	})
	defer func() { _ = db.Close() }()
	s := &PGStore{db: db, ring: ring}

	got, err := s.DeveloperByUser(context.Background(), "u-1")
	if err != nil {
		t.Fatalf("DeveloperByUser cross-lang vector error: %v", err)
	}
	if got == nil || got.AccessKey != "ak-123" || got.PushMode != "webhook" || got.AppSecret != vipCrossLangPlaintext {
		t.Fatalf("unexpected DeveloperRow: %+v", got)
	}
	if strings.Contains(q, "hook_url") || !strings.Contains(q, "access_key") {
		t.Fatalf("api_developer_config query must keep access_key and drop hook_url: %s", q)
	}

	// 明文、缺主密钥、篡改密文全部 fail-closed 且不泄漏密文。
	for _, tc := range []struct {
		name string
		sec  string
		ring *secretx.KeyRing
	}{
		{"plaintext", "plain-secret", ring},
		{"missing ring", vipCrossLangJavaVector, nil},
		{"tampered", vipCrossLangJavaVector[:len(vipCrossLangJavaVector)-4] + "AAAA", ring},
	} {
		db2 := sql.OpenDB(vipTestConnector{devRow: []driver.Value{"ak-1", "ws", tc.sec}})
		s2 := &PGStore{db: db2, ring: tc.ring}
		row, err := s2.DeveloperByUser(context.Background(), "u-1")
		_ = db2.Close()
		if err == nil || row != nil {
			t.Fatalf("%s must fail closed, got row=%+v err=%v", tc.name, row, err)
		}
		if strings.Contains(err.Error(), tc.sec) {
			t.Fatalf("%s error leaked secret material: %v", tc.name, err)
		}
	}
}

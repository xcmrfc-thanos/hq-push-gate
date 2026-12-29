package channel

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hqpush/gate/packages/secretx"
)

const testProviderKeyHex = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

type provConnector struct {
	mu      sync.Mutex
	rows    [][]driver.Value
	queries []string
}

func (c *provConnector) Connect(context.Context) (driver.Conn, error) { return &provConn{c: c}, nil }
func (c *provConnector) Driver() driver.Driver                        { return provDriver{} }

type provDriver struct{}

func (provDriver) Open(string) (driver.Conn, error) { return &provConn{c: &provConnector{}}, nil }

type provConn struct{ c *provConnector }

func (*provConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*provConn) Close() error                        { return nil }
func (*provConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c *provConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.c.mu.Lock()
	c.c.queries = append(c.c.queries, query)
	rows := append([][]driver.Value(nil), c.c.rows...)
	c.c.mu.Unlock()
	return &provRows{cols: []string{"channel", "config_enc"}, rows: rows}, nil
}

type provRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *provRows) Columns() []string { return r.cols }
func (r *provRows) Close() error      { return nil }
func (r *provRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestConfigProviderClearsCacheWhenChannelDisabled(t *testing.T) {
	ring, err := secretx.LoadKeysWithMap(map[string]string{"HQ_MASTER_KEYS": "k1=" + testProviderKeyHex})
	if err != nil {
		t.Fatalf("load ring: %v", err)
	}
	mailEnc, _ := ring.Encrypt(`{"host":"smtp.qq.com","port":465,"username":"u","password":"p","sender":"u@qq.com"}`)
	smsEnc, _ := ring.Encrypt(`{"provider":"aliyun","ak_id":"ak","ak_secret":"sk","sign":"s","template":"t"}`)

	conn := &provConnector{rows: [][]driver.Value{{"mail", mailEnc}, {"sms", smsEnc}}}
	db := sql.OpenDB(conn)
	defer func() { _ = db.Close() }()

	prov := NewConfigProvider(db, ring, time.Minute)
	if cfg, ok := prov.Mail(context.Background()); !ok || cfg.Host != "smtp.qq.com" {
		t.Fatalf("expected enabled mail config, got ok=%v cfg=%+v", ok, cfg)
	}
	if cfg, ok := prov.SMS(context.Background()); !ok || cfg.AccessKeyID != "ak" {
		t.Fatalf("expected enabled sms config, got ok=%v cfg=%+v", ok, cfg)
	}
	if len(conn.queries) == 0 || !strings.Contains(conn.queries[0], "enabled = TRUE") {
		t.Fatalf("query must use PostgreSQL native BOOLEAN enabled = TRUE: %v", conn.queries)
	}

	// 停用全部渠道后强制刷新：缓存必须清空，不得残留旧值。
	conn.mu.Lock()
	conn.rows = nil
	conn.mu.Unlock()
	prov.Reload()

	if _, ok := prov.Mail(context.Background()); ok {
		t.Fatal("disabled mail channel must clear mailOK cache")
	}
	if _, ok := prov.SMS(context.Background()); ok {
		t.Fatal("disabled sms channel must clear smsOK cache")
	}
}

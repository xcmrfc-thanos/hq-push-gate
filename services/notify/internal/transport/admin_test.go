package transport

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hqpush/gate/packages/secretx"
)

type adminStubConnector struct{ enc string }

func (c adminStubConnector) Connect(context.Context) (driver.Conn, error) {
	return adminStubConn{enc: c.enc}, nil
}
func (c adminStubConnector) Driver() driver.Driver { return adminStubDriver{} }

type adminStubDriver struct{}

func (adminStubDriver) Open(string) (driver.Conn, error) { return adminStubConn{}, nil }

type adminStubConn struct{ enc string }

func (adminStubConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (adminStubConn) Close() error                        { return nil }
func (adminStubConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (c adminStubConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &adminStubRows{
		cols: []string{"id", "channel", "name", "config_enc", "enabled"},
		rows: [][]driver.Value{{"id-1", "mail", "default", c.enc, true}},
	}, nil
}

type adminStubRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *adminStubRows) Columns() []string { return r.cols }
func (r *adminStubRows) Close() error      { return nil }
func (r *adminStubRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestChannelAdminRejectsPrivateSmsAndMailHosts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := sql.Open("pgx", "postgres://hqpush:hqpush@127.0.0.1:1/hqpush?sslmode=disable")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	r := gin.New()
	RegisterChannelAdmin(r, ChannelAdminDeps{DB: db, Token: "tok"})

	cases := []struct {
		path string
		body string
	}{
		{"/internal/v1/channels/sms", `{"provider":"aliyun","ak_id":"a","ak_secret":"b","sign":"s","template":"t","endpoint":"http://127.0.0.1/sms"}`},
		{"/internal/v1/channels/mail", `{"host":"127.0.0.1","port":465,"username":"u","password":"p","sender":"u@example.com"}`},
		{"/internal/v1/channels/mail", `{"host":"169.254.169.254","port":465,"username":"u","password":"p","sender":"u@example.com"}`},
		{"/internal/v1/channels/mail", `{"host":"localhost","port":465,"username":"u","password":"p","sender":"u@example.com"}`},
		{"/internal/v1/channels/mail", `{"host":"smtp.internal","port":465,"username":"u","password":"p","sender":"u@example.com"}`},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPut, tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set("X-Internal-Token", "tok")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s body=%s must be rejected with 400, got %d resp=%s", tc.path, tc.body, w.Code, w.Body.String())
		}
	}
}

func TestChannelAdminReturnsClearErrorOnDecryptFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ring, err := secretx.LoadKeysWithMap(map[string]string{
		"HQ_MASTER_KEYS": "k1=000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f",
	})
	if err != nil {
		t.Fatalf("load ring: %v", err)
	}
	db := sql.OpenDB(adminStubConnector{enc: "v1:k1:tampered-ciphertext"})
	defer func() { _ = db.Close() }()

	r := gin.New()
	RegisterChannelAdmin(r, ChannelAdminDeps{DB: db, Ring: ring, Token: "tok"})
	req := httptest.NewRequest(http.MethodGet, "/internal/v1/channels", nil)
	req.Header.Set("X-Internal-Token", "tok")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("decrypt failure must return 500 error (not empty {}), got %d body=%s", w.Code, w.Body.String())
	}
}

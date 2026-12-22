package transport

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestChannelAdminRejectsSmsPrivateEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := sql.Open("pgx", "postgres://hqpush:hqpush@127.0.0.1:1/hqpush?sslmode=disable")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	r := gin.New()
	RegisterChannelAdmin(r, ChannelAdminDeps{DB: db, Token: "tok"})

	body := `{"provider":"aliyun","ak_id":"a","ak_secret":"b","sign":"s","template":"t","endpoint":"http://127.0.0.1/sms"}`
	req := httptest.NewRequest(http.MethodPut, "/internal/v1/channels/sms", bytes.NewBufferString(body))
	req.Header.Set("X-Internal-Token", "tok")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("private SMS endpoint must be rejected with 400, got %d body=%s", w.Code, w.Body.String())
	}
}

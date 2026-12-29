package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/obs"
)

func TestReadyzChecksClickHouseAndDoris(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ckReady := true
	dorisReady := true
	r := NewRouter(obs.NewMetrics(), func(context.Context) error {
		if !ckReady {
			return errors.New("clickhouse not ready")
		}
		if !dorisReady {
			return errors.New("doris not ready")
		}
		return nil
	})

	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d want 200", w.Code)
	}

	dorisReady = false
	req = httptest.NewRequest(http.MethodGet, "/readyz", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("doris unready status=%d want 503", w.Code)
	}
}

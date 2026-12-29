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

func TestReadyzReflectsReadinessCheck(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ready := true
	r := NewRouter(obs.NewMetrics(), func(context.Context) error {
		if !ready {
			return errors.New("dependency not ready")
		}
		return nil
	})

	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ready status=%d want 200", w.Code)
	}

	ready = false
	req = httptest.NewRequest(http.MethodGet, "/readyz", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unready status=%d want 503", w.Code)
	}
}

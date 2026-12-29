package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
)

type pingFunc func(context.Context) error

func (f pingFunc) Ping(ctx context.Context) error { return f(ctx) }

func TestReadyzChecksDatabaseBreakersAndTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	metrics := obs.NewMetrics()

	cfg := resilience.DefaultConfig()
	cfg.MaxFailures = 1
	cfg.OpenTimeout = time.Minute
	b := resilience.NewBreaker("test_dep", cfg, nil)

	var gotDeadline bool
	engine := NewEngine(metrics, pingFunc(func(ctx context.Context) error {
		d, ok := ctx.Deadline()
		gotDeadline = ok && time.Until(d) > 0 && time.Until(d) <= 2*time.Second
		return nil
	}), b)

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusOK || !gotDeadline {
		t.Fatalf("readyz healthy: code=%d gotDeadline=%v", w.Code, gotDeadline)
	}

	// 熔断器开路时 /readyz 必须返回 503。
	_ = b.Do(context.Background(), func(context.Context) error { return errors.New("boom") })
	w2 := httptest.NewRecorder()
	engine.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w2.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz with open breaker: code=%d, want 503", w2.Code)
	}

	// 数据库探针失败时 /readyz 必须返回 503。
	engineFail := NewEngine(metrics, pingFunc(func(context.Context) error { return errors.New("db down") }))
	w3 := httptest.NewRecorder()
	engineFail.ServeHTTP(w3, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w3.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz with db error: code=%d, want 503", w3.Code)
	}
}

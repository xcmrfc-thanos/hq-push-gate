package transport

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/config"
)

func TestRumProdProfileRejectsWildcardCORSEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("prod wildcard config fails closed with 403", func(t *testing.T) {
		t.Setenv("HQ_PROFILE", "prod")
		t.Setenv("RUM_ALLOWED_ORIGINS", "*")
		cfg := config.LoadRum()
		m := obs.NewMetrics()
		h := httpx.NewGinEngine(m, nil)
		RegisterRum(h, cfg, m)

		rr := postRumEvent(t, h, map[string]any{
			"app": "pc-web", "type": "page_load", "duration_ms": 120,
		}, map[string]string{"Origin": "https://any.example.com"})
		if rr.Code != http.StatusForbidden {
			t.Fatalf("HQ_PROFILE=prod with '*' status=%d, want 403", rr.Code)
		}
		if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("rejected prod wildcard must not emit ACAO header, got %q", got)
		}
	})

	t.Run("prod strips wildcard and allows only explicit origins", func(t *testing.T) {
		t.Setenv("HQ_PROFILE", "prod")
		t.Setenv("RUM_ALLOWED_ORIGINS", "*,https://app.example.com")
		cfg := config.LoadRum()
		m := obs.NewMetrics()
		h := httpx.NewGinEngine(m, nil)
		RegisterRum(h, cfg, m)

		rr := postRumEvent(t, h, map[string]any{
			"app": "pc-web", "type": "page_load", "duration_ms": 80,
		}, map[string]string{"Origin": "https://app.example.com"})
		if rr.Code != http.StatusNoContent {
			t.Fatalf("explicit prod origin status=%d, want 204", rr.Code)
		}
		if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
			t.Fatalf("ACAO=%q, want https://app.example.com", got)
		}
		if got := rr.Header().Get("Vary"); got != "Origin" {
			t.Fatalf("Vary=%q, want Origin", got)
		}

		rrEvil := postRumEvent(t, h, map[string]any{
			"app": "pc-web", "type": "page_load", "duration_ms": 80,
		}, map[string]string{"Origin": "https://evil.example.com"})
		if rrEvil.Code != http.StatusForbidden {
			t.Fatalf("disallowed prod origin status=%d, want 403", rrEvil.Code)
		}
	})
}

func TestRumRateLimitConcurrent429AndBoundedCap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := obs.NewMetrics()
	h := httpx.NewGinEngine(m, nil)
	RegisterRum(h, config.RumConfig{
		AllowedOrigins:      []string{"*"},
		MaxBodyBytes:        1024,
		RateLimitRPS:        0.1,
		RateLimitBurst:      3,
		RateLimitMaxEntries: 32,
		RateLimitIdleTTL:    time.Minute,
	}, m)

	payload := []byte(`{"app":"pc-web","type":"page_load","duration_ms":50}`)

	var okCount, limitedCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/rum", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = "198.51.100.42:12345"
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			switch rr.Code {
			case http.StatusNoContent:
				okCount.Add(1)
			case http.StatusTooManyRequests:
				limitedCount.Add(1)
			default:
				t.Errorf("unexpected status=%d", rr.Code)
			}
		}()
	}
	wg.Wait()
	if okCount.Load() != 3 || limitedCount.Load() != 17 {
		t.Fatalf("phase 1 same-IP ok=%d limited=%d, want 3/17", okCount.Load(), limitedCount.Load())
	}

	var floodBypass atomic.Int32
	for i := 0; i < 80; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/rum", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = fmt.Sprintf("203.0.113.%d:44321", idx+1)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusNoContent {
				t.Errorf("fresh spoofed IP %d status=%d, want 204", idx, rr.Code)
			}
		}(i)
	}
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/rum", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = "198.51.100.42:12345"
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code == http.StatusNoContent {
				floodBypass.Add(1)
			} else if rr.Code != http.StatusTooManyRequests {
				t.Errorf("throttled IP during flood unexpected status=%d", rr.Code)
			}
		}()
	}

	wg.Wait()
	if floodBypass.Load() != 0 {
		t.Fatalf("throttled IP bypassed 429 during spoofed flood: %d times", floodBypass.Load())
	}
	if v, _ := rumMetricValue(t, m, "rum_events_rejected_total", map[string]string{"reason": "rate_limited"}); v != 37 {
		t.Fatalf("rate_limited rejections=%v, want 37", v)
	}
}

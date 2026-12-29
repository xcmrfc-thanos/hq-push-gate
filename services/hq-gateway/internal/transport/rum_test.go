package transport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/config"
)

func newRumTestRouter(origins ...string) (http.Handler, *obs.Metrics) {
	gin.SetMode(gin.TestMode)
	if len(origins) == 0 {
		origins = []string{"*"}
	}
	m := obs.NewMetrics()
	r := httpx.NewGinEngine(m, nil)
	RegisterRum(r, config.RumConfig{AllowedOrigins: origins, MaxBodyBytes: 1024}, m)
	return r, m
}

func postRumEvent(t *testing.T, h http.Handler, ev any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/rum", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func rumMetricValue(t *testing.T, m *obs.Metrics, name string, labels map[string]string) (float64, uint64) {
	t.Helper()
	mfs, err := m.Registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, metric := range mf.GetMetric() {
			match := true
			got := map[string]string{}
			for _, lp := range metric.GetLabel() {
				got[lp.GetName()] = lp.GetValue()
			}
			for k, v := range labels {
				if got[k] != v {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			if metric.GetCounter() != nil {
				return metric.GetCounter().GetValue(), 0
			}
			if metric.GetHistogram() != nil {
				return metric.GetHistogram().GetSampleSum(), metric.GetHistogram().GetSampleCount()
			}
		}
	}
	t.Fatalf("metric %s%v not found", name, labels)
	return 0, 0
}

func TestRumHealthAndMetrics(t *testing.T) {
	h, _ := newRumTestRouter()
	for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, rr.Code)
		}
	}
}

func TestRumPageLoadAndFirstScreenMetrics(t *testing.T) {
	h, m := newRumTestRouter()
	rr := postRumEvent(t, h, map[string]any{
		"app": "pc-web", "type": "page_load", "path": "/quotes", "duration_ms": 1200,
	}, nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("page_load status = %d body=%s", rr.Code, rr.Body.String())
	}
	if v, _ := rumMetricValue(t, m, "rum_page_loads_total", map[string]string{"app": "pc-web"}); v != 1 {
		t.Fatalf("rum_page_loads_total = %v, want 1", v)
	}
	if sum, count := rumMetricValue(t, m, "rum_page_load_seconds", map[string]string{"app": "pc-web"}); sum < 1.19 || count != 1 {
		t.Fatalf("rum_page_load_seconds sum=%v count=%d", sum, count)
	}

	rr = postRumEvent(t, h, map[string]any{
		"app": "h5", "type": "first_screen", "metric": "fcp", "duration_ms": 850,
	}, nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("first_screen status = %d", rr.Code)
	}
	if sum, count := rumMetricValue(t, m, "rum_first_screen_seconds", map[string]string{"app": "h5", "metric": "fcp"}); sum < 0.84 || count != 1 {
		t.Fatalf("rum_first_screen_seconds sum=%v count=%d", sum, count)
	}
	rr = postRumEvent(t, h, map[string]any{
		"app": "h5", "type": "first_screen", "metric": "user-controlled", "duration_ms": 100,
	}, nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("first_screen fallback status = %d", rr.Code)
	}
	if _, count := rumMetricValue(t, m, "rum_first_screen_seconds", map[string]string{"app": "h5", "metric": "first_screen"}); count != 1 {
		t.Fatalf("fallback metric count = %d, want 1", count)
	}
}

func TestRumJSErrorAndAPIFailureMetrics(t *testing.T) {
	h, m := newRumTestRouter()
	for _, typ := range []string{"js_error", "unhandledrejection"} {
		rr := postRumEvent(t, h, map[string]any{
			"app": "pc-web", "type": typ, "message": "boom", "path": "/",
		}, nil)
		if rr.Code != http.StatusNoContent {
			t.Fatalf("%s status = %d", typ, rr.Code)
		}
	}
	if v, _ := rumMetricValue(t, m, "rum_js_errors_total", map[string]string{"app": "pc-web", "kind": "js_error"}); v != 1 {
		t.Fatalf("js_error metric = %v", v)
	}
	if v, _ := rumMetricValue(t, m, "rum_js_errors_total", map[string]string{"app": "pc-web", "kind": "unhandledrejection"}); v != 1 {
		t.Fatalf("unhandledrejection metric = %v", v)
	}

	rr := postRumEvent(t, h, map[string]any{
		"app": "pc-web", "type": "api_failure", "method": "GET", "endpoint": "/api/v1/quote/snapshot", "status": 503,
	}, nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("api_failure status = %d", rr.Code)
	}
	if v, _ := rumMetricValue(t, m, "rum_api_failures_total", map[string]string{"app": "pc-web", "status_class": "5xx"}); v != 1 {
		t.Fatalf("api_failure 5xx metric = %v", v)
	}

	rr = postRumEvent(t, h, map[string]any{
		"app": "pc-web", "type": "api_failure", "method": "GET", "endpoint": "/api/v1/alerts", "status": 0,
	}, nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("network api_failure status = %d", rr.Code)
	}
	if v, _ := rumMetricValue(t, m, "rum_api_failures_total", map[string]string{"app": "pc-web", "status_class": "network"}); v != 1 {
		t.Fatalf("api_failure network metric = %v", v)
	}
}

func TestRumRejectsInvalidEventsAndOversizedBody(t *testing.T) {
	h, m := newRumTestRouter()
	cases := []struct {
		name string
		body string
		code int
	}{
		{"bad json", "{", http.StatusBadRequest},
		{"unknown type", `{"app":"pc-web","type":"unknown"}`, http.StatusBadRequest},
		{"negative duration", `{"app":"pc-web","type":"page_load","duration_ms":-1}`, http.StatusBadRequest},
		{"too large duration", `{"app":"pc-web","type":"page_load","duration_ms":9999999}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/rum", strings.NewReader(tc.body))
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != tc.code {
			t.Fatalf("%s: status = %d, want %d", tc.name, rr.Code, tc.code)
		}
	}
	if v, _ := rumMetricValue(t, m, "rum_events_rejected_total", map[string]string{"reason": "bad_json"}); v < 1 {
		t.Fatalf("bad_json rejections = %v, want >=1", v)
	}

	big := `{"app":"pc-web","type":"js_error","message":"` + strings.Repeat("x", 2048) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/rum", strings.NewReader(big))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", rr.Code)
	}
}

func TestRumCORSAndFailClosedEmptyOrigins(t *testing.T) {
	h, _ := newRumTestRouter("https://app.example.com")
	rr := postRumEvent(t, h, map[string]any{"app": "pc-web", "type": "page_load", "duration_ms": 10},
		map[string]string{"Origin": "https://app.example.com"})
	if rr.Code != http.StatusNoContent || rr.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Fatalf("allowed origin status=%d header=%q", rr.Code, rr.Header().Get("Access-Control-Allow-Origin"))
	}
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/rum", nil)
	req.Header.Set("Origin", "https://app.example.com")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent || rr.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Fatalf("preflight status=%d headers=%v", rr.Code, rr.Header())
	}
	rr = postRumEvent(t, h, map[string]any{"app": "pc-web", "type": "page_load", "duration_ms": 10},
		map[string]string{"Origin": "https://evil.example.com"})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("disallowed origin status = %d, want 403", rr.Code)
	}
	gin.SetMode(gin.TestMode)
	m := obs.NewMetrics()
	fc := httpx.NewGinEngine(m, nil)
	RegisterRum(fc, config.RumConfig{AllowedOrigins: nil, MaxBodyBytes: 1024}, m)
	rr = postRumEvent(t, fc, map[string]any{"app": "pc-web", "type": "page_load", "duration_ms": 10},
		map[string]string{"Origin": "https://app.example.com"})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("empty origins must fail-closed with 403, got %d", rr.Code)
	}
}

func TestRumRateLimitPerIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := obs.NewMetrics()
	h := httpx.NewGinEngine(m, nil)
	RegisterRum(h, config.RumConfig{
		AllowedOrigins: []string{"*"}, MaxBodyBytes: 1024,
		RateLimitRPS: 1, RateLimitBurst: 2,
	}, m)
	ev := map[string]any{"app": "pc-web", "type": "page_load", "duration_ms": 10}
	for i := 0; i < 2; i++ {
		rr := postRumEvent(t, h, ev, nil)
		if rr.Code != http.StatusNoContent {
			t.Fatalf("request %d status=%d want 204", i, rr.Code)
		}
	}
	rr := postRumEvent(t, h, ev, nil)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd request status=%d want 429, body=%s", rr.Code, rr.Body.String())
	}
	if v, _ := rumMetricValue(t, m, "rum_events_rejected_total", map[string]string{"reason": "rate_limited"}); v != 1 {
		t.Fatalf("rate_limited rejections=%v want 1", v)
	}
}

func TestRumUnknownAppCollapsedToOther(t *testing.T) {
	h, m := newRumTestRouter("*")
	rr := postRumEvent(t, h, map[string]any{"app": "evil-high-cardinality-app", "type": "page_load", "duration_ms": 10}, nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status=%d", rr.Code)
	}
	if v, _ := rumMetricValue(t, m, "rum_page_loads_total", map[string]string{"app": "other"}); v != 1 {
		t.Fatalf("unknown app should collapse to other, got %v", v)
	}
}

func TestRumTraceparentPropagatedAndGenerated(t *testing.T) {
	h, _ := newRumTestRouter("*")
	incomingTP := "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	rr := postRumEvent(t, h, map[string]any{
		"app": "pc-web", "type": "page_load", "duration_ms": 10,
	}, map[string]string{obs.TraceparentHeader: incomingTP})
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get(obs.TraceparentHeader); !strings.HasPrefix(got, "00-0123456789abcdef0123456789abcdef-") {
		t.Fatalf("traceparent=%q, want incoming trace id prefix", got)
	}

	for _, path := range []string{"/healthz", "/metrics", "/api/v1/rum"} {
		method := http.MethodGet
		if path == "/api/v1/rum" {
			method = http.MethodOptions
		}
		req := httptest.NewRequest(method, path, nil)
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if !strings.HasPrefix(rr.Header().Get(obs.TraceparentHeader), "00-") {
			t.Fatalf("%s %s missing W3C traceparent: %q", method, path, rr.Header().Get(obs.TraceparentHeader))
		}
	}
}

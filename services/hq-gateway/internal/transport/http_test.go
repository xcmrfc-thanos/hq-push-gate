package transport

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/application"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

type stubPublisher struct{}

func (stubPublisher) PublishTick(context.Context, *domain.Tick) error { return nil }

func newTestRouter(maxBatch int) *gin.Engine {
	gin.SetMode(gin.TestMode)
	m := obs.NewMetrics()
	svc := application.NewIngestService(stubPublisher{}, slog.Default(), m)
	return NewRouter(svc, maxBatch, m, nil, "test-ingest-token", 1000)
}

func TestIngestTicksRequiresToken(t *testing.T) {
	r := newTestRouter(10)
	body := `[{"market":0,"symbol":"600000","last_price":10,"timestamp_ms":1}]`

	for name, token := range map[string]string{
		"missing token": "",
		"wrong token":   "wrong",
	} {
		req := httptest.NewRequest(http.MethodPost, "/ingest/ticks", strings.NewReader(body))
		if token != "" {
			req.Header.Set("X-Internal-Token", token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status=%d want 401, body=%s", name, w.Code, w.Body.String())
		}
	}
}

func TestIngestTicksAcceptsValidRequest(t *testing.T) {
	r := newTestRouter(10)
	body := `[{"market":0,"symbol":"600000","last_price":10,"timestamp_ms":1}]`
	req := httptest.NewRequest(http.MethodPost, "/ingest/ticks", strings.NewReader(body))
	req.Header.Set("X-Internal-Token", "test-ingest-token")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d want 200, body=%s", w.Code, w.Body.String())
	}
	if !strings.HasPrefix(w.Header().Get(obs.TraceparentHeader), "00-") {
		t.Fatalf("missing W3C traceparent header: %q", w.Header().Get(obs.TraceparentHeader))
	}
	var resp struct {
		Code int              `json:"code"`
		Data map[string]int64 `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Code != 0 || resp.Data["accepted"] != 1 || resp.Data["rejected"] != 0 {
		t.Fatalf("unexpected response: %s", w.Body.String())
	}
}

func TestIngestTicksRejectsOversizedBody(t *testing.T) {
	r := newTestRouter(2)
	body := `["` + strings.Repeat("x", 4096) + `"]`
	req := httptest.NewRequest(http.MethodPost, "/ingest/ticks", strings.NewReader(body))
	req.Header.Set("X-Internal-Token", "test-ingest-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d want 413, body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Code != 41301 || resp.Msg != "payload too large" {
		t.Fatalf("unexpected error body: %s", w.Body.String())
	}
}

func TestIngestTicksRejectsNilElement(t *testing.T) {
	r := newTestRouter(10)
	for name, body := range map[string]string{
		"only null":       `[null]`,
		"mixed with null": `[{"market":0,"symbol":"600000","last_price":10,"timestamp_ms":1},null]`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/ingest/ticks", strings.NewReader(body))
		req.Header.Set("X-Internal-Token", "test-ingest-token")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: status=%d want 400, body=%s", name, w.Code, w.Body.String())
		}
		var resp struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: decode response: %v", name, err)
		}
		if resp.Code != 40004 {
			t.Fatalf("%s: code=%d want 40004, body=%s", name, resp.Code, w.Body.String())
		}
	}
}

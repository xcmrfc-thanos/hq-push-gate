package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/services/notify/internal/application"
)

type fakeEndpointLookup struct {
	eps []*application.WebhookEndpointRow
}

func (f fakeEndpointLookup) WebhookEndpointsByUser(_ context.Context, _ string) ([]*application.WebhookEndpointRow, error) {
	return f.eps, nil
}

func TestHookTestEndpoint_AuthAndValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterHookTest(r, fakeEndpointLookup{eps: []*application.WebhookEndpointRow{{
		ID: "ep-1", EndpointType: "webhook", URL: "https://127.0.0.1/hook", Secret: "sk_test",
	}}}, "tok-123")

	req := httptest.NewRequest(http.MethodPost, "/internal/v1/hooks/test", bytes.NewBufferString(`{"user_id":"01900000-0000-7000-8000-000000000001"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/internal/v1/hooks/test", bytes.NewBufferString(`{"user_id":"01900000-0000-7000-8000-000000000001"}`))
	req.Header.Set("X-Internal-Token", "tok-123")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on loopback url, got %d body=%s", w.Code, w.Body.String())
	}
	var env struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Code != 40010 {
		t.Fatalf("expected code 40010, got %+v err=%v", env, err)
	}

	r2 := gin.New()
	RegisterHookTest(r2, fakeEndpointLookup{}, "tok-123")
	req = httptest.NewRequest(http.MethodPost, "/internal/v1/hooks/test", bytes.NewBufferString(`{"user_id":"01900000-0000-7000-8000-000000000009"}`))
	req.Header.Set("X-Internal-Token", "tok-123")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r2.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when unconfigured, got %d", w.Code)
	}
}

type fakeRadarStore struct {
	eps   []*application.WebhookEndpointRow
	email string
}

func (f fakeRadarStore) WebhookEndpointsByUser(_ context.Context, _ string) ([]*application.WebhookEndpointRow, error) {
	return f.eps, nil
}
func (f fakeRadarStore) EmailOfUser(_ context.Context, _ string) (string, error) {
	return f.email, nil
}

func TestRadarHookEndpoint_ValidationAndSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterRadarHook(r, fakeRadarStore{}, nil, "tok-radar")

	req := httptest.NewRequest(http.MethodPost, "/internal/v1/hooks/radar",
		bytes.NewBufferString(`{"user_id":"u-1","radar_id":"r-1","radar_name":"测试","channel":"webhook","symbols":[]}`))
	req.Header.Set("X-Internal-Token", "tok-radar")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty symbols, got %d", w.Code)
	}

	for _, ch := range []string{"feishu", "wecom", "webhook"} {
		req = httptest.NewRequest(http.MethodPost, "/internal/v1/hooks/radar",
			bytes.NewBufferString(`{"user_id":"u-1","radar_id":"r-1","radar_name":"测试","channel":"`+ch+`","symbols":[{"symbol":"600519","name":"贵州茅台","last":1500,"pct":3.2}]}`))
		req.Header.Set("X-Internal-Token", "tok-radar")
		req.Header.Set("Content-Type", "application/json")
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on unbound %s, got %d body=%s", ch, w.Code, w.Body.String())
		}
	}

	text := formatRadarSummaryText("主升浪", "radar_enter", "A_SHARE",
		[]RadarSymbolItem{{Symbol: "600519", Name: "贵州茅台", Last: 1500, Pct: 4.2, HitReason: "均线多头"}}, 1730000000000)
	if !bytes.Contains([]byte(text), []byte("贵州茅台(600519)")) || !bytes.Contains([]byte(text), []byte("新入池")) {
		t.Fatalf("unexpected summary text: %s", text)
	}
}

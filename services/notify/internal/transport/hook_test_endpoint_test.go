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

type fakeDevLookup struct {
	row *application.DeveloperRow
}

func (f fakeDevLookup) DeveloperByUser(_ context.Context, _ string) (*application.DeveloperRow, error) {
	return f.row, nil
}

func TestHookTestEndpoint_AuthAndValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterHookTest(r, fakeDevLookup{row: &application.DeveloperRow{
		PushMode:  "webhook",
		HookURL:   "https://127.0.0.1/hook",
		AppSecret: "sk_test",
	}}, "tok-123")

	// 无 token -> 401
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/hooks/test", bytes.NewBufferString(`{"user_id":"01900000-0000-7000-8000-000000000001"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}

	// 内网地址被 SSRF 校验拒绝 -> 400 / code=40010
	req = httptest.NewRequest(http.MethodPost, "/internal/v1/hooks/test", bytes.NewBufferString(`{"user_id":"01900000-0000-7000-8000-000000000001"}`))
	req.Header.Set("X-Internal-Token", "tok-123")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on loopback hook_url, got %d body=%s", w.Code, w.Body.String())
	}
	var env struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Code != 40010 {
		t.Fatalf("expected code 40010, got %+v err=%v", env, err)
	}

	// 未配置 hook_url -> 400
	r2 := gin.New()
	RegisterHookTest(r2, fakeDevLookup{row: nil}, "tok-123")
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
	dev   *application.DeveloperRow
	vip   *application.VipRow
	email string
}

func (f fakeRadarStore) DeveloperByUser(_ context.Context, _ string) (*application.DeveloperRow, error) {
	return f.dev, nil
}
func (f fakeRadarStore) VipByID(_ context.Context, _ string) (*application.VipRow, error) {
	return f.vip, nil
}
func (f fakeRadarStore) EmailOfUser(_ context.Context, _ string) (string, error) {
	return f.email, nil
}

func TestRadarHookEndpoint_ValidationAndSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterRadarHook(r, fakeRadarStore{
		dev: &application.DeveloperRow{HookURL: "https://127.0.0.1/hook", AppSecret: "sk"},
		vip: &application.VipRow{},
	}, nil, "tok-radar")

	// 缺少 symbols -> 400
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/hooks/radar",
		bytes.NewBufferString(`{"user_id":"01900000-0000-7000-8000-000000000001","radar_id":"01900000-0000-7000-8000-000000000005","radar_name":"测试","channel":"webhook","symbols":[]}`))
	req.Header.Set("X-Internal-Token", "tok-radar")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty symbols, got %d", w.Code)
	}

	// 未绑定飞书 -> 400
	req = httptest.NewRequest(http.MethodPost, "/internal/v1/hooks/radar",
		bytes.NewBufferString(`{"user_id":"01900000-0000-7000-8000-000000000001","radar_id":"01900000-0000-7000-8000-000000000005","radar_name":"测试","channel":"feishu","symbols":[{"symbol":"600519","name":"贵州茅台","last":1500,"pct":3.2}]}`))
	req.Header.Set("X-Internal-Token", "tok-radar")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unbound feishu, got %d", w.Code)
	}

	text := formatRadarSummaryText("主升浪", "radar_enter", "A_SHARE",
		[]RadarSymbolItem{{Symbol: "600519", Name: "贵州茅台", Last: 1500, Pct: 4.2, HitReason: "均线多头"}}, 1730000000000)
	if !bytes.Contains([]byte(text), []byte("贵州茅台(600519)")) || !bytes.Contains([]byte(text), []byte("新入池")) {
		t.Fatalf("unexpected summary text: %s", text)
	}
}

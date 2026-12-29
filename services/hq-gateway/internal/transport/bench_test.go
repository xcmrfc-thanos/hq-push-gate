package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
)

type fakeSimController struct{ rate float64 }

func (f *fakeSimController) UpdateRate(r float64) { f.rate = r }
func (f *fakeSimController) Rate() float64        { return f.rate }

func TestRegisterBenchRejectsEmptyConfiguredToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := httpx.NewGinEngine(nil, nil)
	RegisterBench(r, &fakeSimController{}, "")

	req := httptest.NewRequest(http.MethodPost, "/internal/bench/tick-source", strings.NewReader(`{"rate":10}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("empty configured token must reject with 401, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestRegisterBenchValidAndOversizedBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := httpx.NewGinEngine(nil, nil)
	ctrl := &fakeSimController{}
	RegisterBench(r, ctrl, "secret-token")

	// Valid request updates rate.
	req := httptest.NewRequest(http.MethodPost, "/internal/bench/tick-source", strings.NewReader(`{"rate":42.5}`))
	req.Header.Set("X-Internal-Token", "secret-token")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || ctrl.Rate() != 42.5 {
		t.Fatalf("status=%d rate=%v want 200/42.5, body=%s", w.Code, ctrl.Rate(), w.Body.String())
	}
	var resp struct {
		Code int                `json:"code"`
		Data map[string]float64 `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Code != 0 || resp.Data["rate"] != 42.5 {
		t.Fatalf("unexpected response: %s", w.Body.String())
	}

	// Oversized request body rejected with 413.
	big := `{"rate":1,"pad":"` + strings.Repeat("a", benchMaxBodyBytes+1024) + `"}`
	req = httptest.NewRequest(http.MethodPost, "/internal/bench/tick-source", strings.NewReader(big))
	req.Header.Set("X-Internal-Token", "secret-token")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status=%d want 413, body=%s", w.Code, w.Body.String())
	}
}

func TestRegisterBenchNilControllerReturnsConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := httpx.NewGinEngine(nil, nil)
	RegisterBench(r, nil, "secret-token")

	req := httptest.NewRequest(http.MethodPost, "/internal/bench/tick-source", strings.NewReader(`{"rate":10}`))
	req.Header.Set("X-Internal-Token", "secret-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("status=%d want 409, body=%s", w.Code, w.Body.String())
	}
}

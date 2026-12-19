package obs

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTraceIDFromHeaders(t *testing.T) {
	h := http.Header{}
	h.Set(TraceHeader, "abc123")
	if got := TraceIDFromHeaders(h); got != "abc123" {
		t.Fatalf("X-Trace-Id: got %q", got)
	}
	h = http.Header{}
	h.Set(TraceparentHeader, "00-0123456789ABCDEF0123456789abcdef-0123456789abcdef-01")
	if got := TraceIDFromHeaders(h); got != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("traceparent fallback: got %q", got)
	}
	h = http.Header{}
	h.Set(TraceparentHeader, "00-invalid-01")
	if got := TraceIDFromHeaders(h); got != "" {
		t.Fatalf("invalid traceparent: got %q", got)
	}
}

func TestTraceMiddlewareWritesBothHeaders(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := TraceFromCtx(r.Context()); got != "0123456789abcdef0123456789abcdef" {
			t.Errorf("ctx trace: %q", got)
		}
	})
	h := TraceMiddleware(next)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(TraceparentHeader, "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get(TraceHeader) != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("X-Trace-Id response: %q", rec.Header().Get(TraceHeader))
	}
	tp := rec.Header().Get(TraceparentHeader)
	if len(tp) < 10 || tp[:35] != "00-0123456789abcdef0123456789abcdef" {
		t.Fatalf("traceparent response: %q", tp)
	}
}

func TestNormalizeTraceID(t *testing.T) {
	if got := NormalizeTraceID("abc123"); got != "00000000000000000000000000abc123" {
		t.Fatalf("normalize: %q", got)
	}
}

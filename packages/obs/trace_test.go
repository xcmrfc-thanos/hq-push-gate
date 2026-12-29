package obs

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTraceIDFromHeadersPureW3C(t *testing.T) {
	// 忽略旧自研 X-Trace-Id 头
	h := http.Header{}
	h.Set("X-Trace-Id", "abc123")
	if got := TraceIDFromHeaders(h); got != "" {
		t.Fatalf("legacy X-Trace-Id must be ignored, got %q", got)
	}
	// 合法 traceparent（大小写不敏感）
	h = http.Header{}
	h.Set(TraceparentHeader, "00-0123456789ABCDEF0123456789abcdef-0123456789abcdef-01")
	if got := TraceIDFromHeaders(h); got != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("traceparent: got %q", got)
	}
	// 拒绝非法格式、非 hex、全零 trace-id / parent-id、version ff
	for _, bad := range []string{
		"",
		"00-invalid-01",
		"00-00000000000000000000000000000000-0123456789abcdef-01",
		"00-0123456789abcdef0123456789abcdef-0000000000000000-01",
		"00-zzzz456789abcdef0123456789abcdef-0123456789abcdef-01",
		"ff-0123456789abcdef0123456789abcdef-0123456789abcdef-01",
		"00-0123456789abcdef0123456789abcdef-0123456789abcdef-zz",
	} {
		h = http.Header{}
		h.Set(TraceparentHeader, bad)
		if got := TraceIDFromHeaders(h); got != "" {
			t.Fatalf("invalid traceparent %q must be rejected, got %q", bad, got)
		}
	}
}

func TestTraceMiddlewareWritesTraceparentOnly(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := TraceFromCtx(r.Context()); got != "0123456789abcdef0123456789abcdef" {
			t.Errorf("ctx trace: %q", got)
		}
	})
	h := TraceMiddleware(next)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Trace-Id", "legacy-ignored")
	req.Header.Set(TraceparentHeader, "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Trace-Id"); got != "" {
		t.Fatalf("must not emit legacy X-Trace-Id header, got %q", got)
	}
	tp := rec.Header().Get(TraceparentHeader)
	if len(tp) < 35 || tp[:35] != "00-0123456789abcdef0123456789abcdef" {
		t.Fatalf("traceparent response: %q", tp)
	}
}

func TestNewTraceIDIsValid32HexNonZero(t *testing.T) {
	id := NewTraceID()
	if len(id) != 32 || !isHexString(id) || id == zeroTraceID {
		t.Fatalf("NewTraceID()=%q, want non-zero 32 lowercase hex", id)
	}
}

func TestNormalizeTraceID(t *testing.T) {
	if got := NormalizeTraceID("abc123"); got != "00000000000000000000000000abc123" {
		t.Fatalf("normalize: %q", got)
	}
}

package obs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
)

// trace_id 贯穿（docs/08 §7.1.3 U1：trace_id 贯穿 HTTP/Kafka/WS）。
// 传播方式：HTTP 用 X-Trace-Id 头并兼容 W3C traceparent（ADR-045）；Kafka 用 x-trace-id/traceparent 消息头。

type traceKey struct{}

// TraceHeader 自研 trace 头名（历史兼容）；TraceparentHeader 为 W3C 标准头。
const (
	TraceHeader       = "X-Trace-Id"
	TraceparentHeader = "traceparent"
)

// NewTraceID 生成 16 位随机 hex trace_id。
func NewTraceID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func newSpanID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// WithTrace 将 trace_id 存入 context。
func WithTrace(ctx context.Context, traceID string) context.Context {
	return context.WithValue(ctx, traceKey{}, traceID)
}

// TraceFromCtx 读取 context 中的 trace_id，缺失返回空串。
func TraceFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(traceKey{}).(string); ok {
		return v
	}
	return ""
}

// EnsureTrace 读取或生成 trace_id（用于链路入口）。
func EnsureTrace(ctx context.Context) (context.Context, string) {
	if id := TraceFromCtx(ctx); id != "" {
		return ctx, id
	}
	id := NewTraceID()
	return WithTrace(ctx, id), id
}

// NormalizeTraceID 归一化为 32 位小写 hex（W3C traceparent trace-id）。
func NormalizeTraceID(id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(id)) {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') {
			b.WriteRune(r)
			if b.Len() == 32 {
				break
			}
		}
	}
	s := b.String()
	if len(s) < 32 {
		s = strings.Repeat("0", 32-len(s)) + s
	}
	return s
}

// TraceparentValue 生成 W3C traceparent 头（version 00 + 32 位 trace-id + 16 位 span-id + sampled 01）。
func TraceparentValue(traceID string) string {
	return "00-" + NormalizeTraceID(traceID) + "-" + newSpanID() + "-01"
}

// TraceIDFromTraceparent 解析 W3C traceparent 的 trace-id 段，非法返回空串。
func TraceIDFromTraceparent(v string) string {
	parts := strings.Split(strings.TrimSpace(v), "-")
	if len(parts) != 4 || len(parts[1]) != 32 {
		return ""
	}
	for _, r := range strings.ToLower(parts[1]) {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return ""
		}
	}
	return strings.ToLower(parts[1])
}

// TraceIDFromHeaders 从 HTTP 头读取 trace_id：X-Trace-Id 优先，traceparent 回退。
func TraceIDFromHeaders(h http.Header) string {
	if id := strings.TrimSpace(h.Get(TraceHeader)); id != "" {
		return id
	}
	return TraceIDFromTraceparent(h.Get(TraceparentHeader))
}

// WriteHTTPTraceHeaders 写入响应头（同时携带 X-Trace-Id 与 W3C traceparent）。
func WriteHTTPTraceHeaders(h http.Header, traceID string) {
	h.Set(TraceHeader, traceID)
	h.Set(TraceparentHeader, TraceparentValue(traceID))
}

// TraceMiddleware HTTP 中间件：入口读取/生成 trace_id，开启 OTel Server Span，
// 写入 context 与响应头（X-Trace-Id + W3C traceparent）。
func TraceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers := make(map[string][]string, len(r.Header))
		for k, v := range r.Header {
			headers[k] = v
		}
		ctx, _, span := StartHTTPRequest(r.Context(), headers, r.Method, r.URL.Path)
		defer span.End()
		WriteHTTPTraceHeadersCtx(w.Header(), ctx)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

package obs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
)

// trace_id 贯穿（见 docs/ops/observability/observability.md）：纯 W3C traceparent 贯穿 HTTP/Kafka/WS。

type traceKey struct{}

// TraceparentHeader 为 W3C 标准链路追踪头。
const TraceparentHeader = "traceparent"

const (
	zeroTraceID = "00000000000000000000000000000000"
	zeroSpanID  = "0000000000000000"
)

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return len(s) > 0
}

// NewTraceID 生成 32 位非全零随机小写 hex trace_id（W3C traceparent）。
func NewTraceID() string {
	var b [16]byte
	for {
		_, _ = rand.Read(b[:])
		if s := hex.EncodeToString(b[:]); s != zeroTraceID {
			return s
		}
	}
}

func newSpanID() string {
	var b [8]byte
	for {
		_, _ = rand.Read(b[:])
		if s := hex.EncodeToString(b[:]); s != zeroSpanID {
			return s
		}
	}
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

// TraceIDFromTraceparent 严格解析 W3C traceparent 的 trace-id 段：
// 校验 version(2 hex, !=ff)、trace-id(32 hex, 非全零)、parent-id(16 hex, 非全零)、flags(2 hex)；非法返回空串。
func TraceIDFromTraceparent(v string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(v)), "-")
	if len(parts) != 4 {
		return ""
	}
	ver, traceID, parentID, flags := parts[0], parts[1], parts[2], parts[3]
	if len(ver) != 2 || !isHexString(ver) || ver == "ff" {
		return ""
	}
	if len(traceID) != 32 || !isHexString(traceID) || traceID == zeroTraceID {
		return ""
	}
	if len(parentID) != 16 || !isHexString(parentID) || parentID == zeroSpanID {
		return ""
	}
	if len(flags) != 2 || !isHexString(flags) {
		return ""
	}
	return traceID
}

// TraceIDFromHeaders 从 HTTP 头读取纯 W3C traceparent 的 trace_id。
func TraceIDFromHeaders(h http.Header) string {
	return TraceIDFromTraceparent(h.Get(TraceparentHeader))
}

// TraceMiddleware HTTP 中间件：入口读取/生成 W3C traceparent，开启 OTel Server Span，
// 写入 context 与响应头（仅 traceparent）。
func TraceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, _, span := StartHTTPRequest(r.Context(), r.Header, r.Method, r.URL.Path)
		defer span.End()
		WriteHTTPTraceHeadersCtx(w.Header(), ctx)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

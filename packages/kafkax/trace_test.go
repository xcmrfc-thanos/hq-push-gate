package kafkax

import (
	"context"
	"strings"
	"testing"

	"github.com/segmentio/kafka-go"

	"github.com/hqpush/gate/packages/obs"
)

func TestContextWithTraceHeaders(t *testing.T) {
	ctx := context.Background()
	// Flink sink 写小写 x-trace-id，Go 生产端写 X-Trace-Id（大小写不敏感兼容）
	m := kafka.Message{Headers: []kafka.Header{{Key: "x-trace-id", Value: []byte("abc123")}}}
	if got := obs.TraceFromCtx(ContextWithTrace(ctx, m)); got != "abc123" {
		t.Fatalf("lowercase x-trace-id: got %q", got)
	}
	m = kafka.Message{Headers: []kafka.Header{{Key: "X-Trace-Id", Value: []byte("def456")}}}
	if got := obs.TraceFromCtx(ContextWithTrace(ctx, m)); got != "def456" {
		t.Fatalf("X-Trace-Id: got %q", got)
	}
}

func TestContextWithTraceparentFallback(t *testing.T) {
	ctx := context.Background()
	m := kafka.Message{Headers: []kafka.Header{{Key: "traceparent",
		Value: []byte("00-0123456789ABCDEF0123456789abcdef-0123456789abcdef-01")}}}
	if got := obs.TraceFromCtx(ContextWithTrace(ctx, m)); got != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("traceparent fallback: got %q", got)
	}
	if got := obs.TraceFromCtx(ContextWithTrace(ctx, kafka.Message{})); got != "" {
		t.Fatalf("empty headers: got %q", got)
	}
}

func TestTraceHeadersEmitsBothHeaders(t *testing.T) {
	ctx := obs.WithTrace(context.Background(), "abc123")
	hdrs := traceHeaders(ctx, nil)
	seenX, seenTP := false, false
	for _, h := range hdrs {
		if h.Key == obs.TraceHeader && string(h.Value) == "abc123" {
			seenX = true
		}
		if h.Key == obs.TraceparentHeader && strings.HasPrefix(string(h.Value), "00-00000000000000000000000000abc123-") {
			seenTP = true
		}
	}
	if !seenX || !seenTP {
		t.Fatalf("expected x-trace-id and traceparent headers, got %+v", hdrs)
	}
}

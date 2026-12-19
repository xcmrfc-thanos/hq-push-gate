package kafkax

import (
	"context"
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

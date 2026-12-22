package kafkax

import (
	"context"
	"strings"
	"testing"

	"github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/trace"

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

func TestTraceHeadersCopiesCallerSlice(t *testing.T) {
	ctx := obs.WithTrace(context.Background(), "abc123")
	base := make([]kafka.Header, 1, 4)
	base[0] = kafka.Header{Key: "x-existing", Value: []byte("keep")}
	out := traceHeaders(ctx, base)
	if len(base) != 1 || base[0].Key != "x-existing" {
		t.Fatalf("caller slice header mutated: %+v", base)
	}
	spare := base[:cap(base)]
	if spare[1].Key != "" || spare[2].Key != "" {
		t.Fatalf("caller backing array was reused: %+v", spare)
	}
	if len(out) != 3 || out[0].Key != "x-existing" {
		t.Fatalf("unexpected trace headers: %+v", out)
	}
}

func TestTraceHeadersRespectsSamplingFlags(t *testing.T) {
	traceID := trace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	spanID := trace.SpanID{1, 2, 3, 4, 5, 6, 7, 8}
	for _, tc := range []struct {
		name  string
		flags trace.TraceFlags
		want  string
	}{
		{"sampled", trace.FlagsSampled, "-01"},
		{"unsampled", 0, "-00"},
	} {
		sc := trace.NewSpanContext(trace.SpanContextConfig{
			TraceID:    traceID,
			SpanID:     spanID,
			TraceFlags: tc.flags,
			Remote:     true,
		})
		ctx := obs.WithTrace(trace.ContextWithSpanContext(context.Background(), sc), "abc123")
		var tp string
		for _, h := range traceHeaders(ctx, nil) {
			if h.Key == obs.TraceparentHeader {
				tp = string(h.Value)
			}
		}
		if !strings.HasSuffix(tp, tc.want) {
			t.Fatalf("%s: traceparent %q should end with %q", tc.name, tp, tc.want)
		}
	}
}

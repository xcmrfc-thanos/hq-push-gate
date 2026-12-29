package kafkax

import (
	"context"
	"strings"
	"testing"

	"github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/trace"
	"time"

	"github.com/hqpush/gate/packages/contract"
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
	w3c := kafka.Message{Headers: []kafka.Header{{Key: "traceparent",
		Value: []byte("00-0123456789abcdef0123456789abcdef-0123456789abcdef-01")}}}
	gotCtx := ContextWithTrace(ctx, w3c)
	if got := obs.TraceFromCtx(gotCtx); got != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("w3c traceparent trace_id: got %q", got)
	}
	if got := obs.TraceIDFromContext(gotCtx); got != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("otel span trace id from traceparent: got %q", got)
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

func TestDeadLetterHeadersPreserveOriginalAndReason(t *testing.T) {
	orig := []kafka.Header{{Key: "x-orig", Value: []byte("1")}}
	hdrs := deadLetterHeaders(contract.TopicAlertEvent, "boom", orig, time.Unix(0, 0).UTC())
	if len(orig) != 1 {
		t.Fatalf("original headers mutated: %+v", orig)
	}
	got := map[string]string{}
	for _, h := range hdrs {
		got[h.Key] = string(h.Value)
	}
	if got["x-source-topic"] != contract.TopicAlertEvent || got["x-reason"] != "boom" || got["x-orig"] != "1" || got["x-deadline"] == "" {
		t.Fatalf("unexpected dead letter headers: %+v", got)
	}
}

func TestDeadLetterWithErrPropagatesPublishFailure(t *testing.T) {
	t.Setenv("KAFKA_TEST", "1")
	w := NewWriter([]string{"127.0.0.1:1"}, nil)
	defer func() { _ = w.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.DeadLetterWithErr(ctx, contract.TopicAlertEvent, []byte("k"), []byte("payload"), "boom"); err == nil {
		t.Fatal("expected DeadLetterWithErr to return publish error")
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

func TestTraceHeadersFallbackToOTelSpanContext(t *testing.T) {
	traceID := trace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	spanID := trace.SpanID{1, 2, 3, 4, 5, 6, 7, 8}
	for _, flags := range []trace.TraceFlags{trace.FlagsSampled, 0} {
		sc := trace.NewSpanContext(trace.SpanContextConfig{
			TraceID: traceID, SpanID: spanID, TraceFlags: flags, Remote: true,
		})
		ctx := trace.ContextWithSpanContext(context.Background(), sc)
		var xID, tp string
		for _, h := range traceHeaders(ctx, nil) {
			switch h.Key {
			case obs.TraceHeader:
				xID = string(h.Value)
			case obs.TraceparentHeader:
				tp = string(h.Value)
			}
		}
		if xID != traceID.String() {
			t.Fatalf("fallback x-trace-id=%q, want %q", xID, traceID.String())
		}
		wantTP := "00-" + traceID.String() + "-" + spanID.String() + "-" + flags.String()
		if tp != wantTP {
			t.Fatalf("fallback traceparent=%q, want %q", tp, wantTP)
		}
	}
}

func TestTraceHeadersNoTraceNoSpanReturnsInput(t *testing.T) {
	base := []kafka.Header{{Key: "x-existing", Value: []byte("keep")}}
	out := traceHeaders(context.Background(), base)
	if len(out) != 1 || out[0].Key != "x-existing" {
		t.Fatalf("unexpected headers: %+v", out)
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

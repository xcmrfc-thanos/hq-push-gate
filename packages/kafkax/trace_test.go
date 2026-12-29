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

func TestContextWithTraceHeadersIgnoresLegacy(t *testing.T) {
	ctx := context.Background()
	for _, key := range []string{"x-trace-id", "X-Trace-Id"} {
		m := kafka.Message{Headers: []kafka.Header{{Key: key, Value: []byte("abc123")}}}
		if got := obs.TraceFromCtx(ContextWithTrace(ctx, m)); got != "" {
			t.Fatalf("legacy %s must be ignored, got %q", key, got)
		}
	}
}

func TestContextWithTraceparentStrict(t *testing.T) {
	ctx := context.Background()
	m := kafka.Message{Headers: []kafka.Header{{Key: "traceparent",
		Value: []byte("00-0123456789ABCDEF0123456789abcdef-0123456789abcdef-01")}}}
	if got := obs.TraceFromCtx(ContextWithTrace(ctx, m)); got != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("traceparent uppercase hex: got %q", got)
	}
	w3c := kafka.Message{Headers: []kafka.Header{{Key: "traceparent",
		Value: []byte("00-0123456789abcdef0123456789abcdef-0123456789abcdef-01")}}}
	gotCtx := ContextWithTrace(ctx, w3c)
	if got := obs.TraceFromCtx(gotCtx); got != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("w3c traceparent trace_id: got %q", got)
	}
	if sc := trace.SpanContextFromContext(gotCtx); !sc.IsValid() || sc.TraceID().String() != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("otel span trace id from traceparent: valid=%v id=%q", sc.IsValid(), sc.TraceID().String())
	}
	for _, bad := range []string{
		"00-00000000000000000000000000000000-0123456789abcdef-01",
		"00-0123456789abcdef0123456789abcdef-0000000000000000-01",
		"00-zzzz456789abcdef0123456789abcdef-0123456789abcdef-01",
		"invalid",
	} {
		msg := kafka.Message{Headers: []kafka.Header{{Key: "traceparent", Value: []byte(bad)}}}
		if got := obs.TraceFromCtx(ContextWithTrace(ctx, msg)); got != "" {
			t.Fatalf("invalid traceparent %q must be rejected, got %q", bad, got)
		}
	}
	if got := obs.TraceFromCtx(ContextWithTrace(ctx, kafka.Message{})); got != "" {
		t.Fatalf("empty headers: got %q", got)
	}
}

func TestTraceHeadersEmitsTraceparentOnly(t *testing.T) {
	ctx := obs.WithTrace(context.Background(), "abc123")
	hdrs := traceHeaders(ctx, nil)
	if len(hdrs) != 1 || hdrs[0].Key != obs.TraceparentHeader {
		t.Fatalf("expected single traceparent header, got %+v", hdrs)
	}
	if !strings.HasPrefix(string(hdrs[0].Value), "00-00000000000000000000000000abc123-") {
		t.Fatalf("unexpected traceparent=%q", string(hdrs[0].Value))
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
	if len(out) != 2 || out[0].Key != "x-existing" || out[1].Key != obs.TraceparentHeader {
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
		hdrs := traceHeaders(ctx, nil)
		if len(hdrs) != 1 || hdrs[0].Key != obs.TraceparentHeader {
			t.Fatalf("expected single traceparent header, got %+v", hdrs)
		}
		wantTP := "00-" + traceID.String() + "-" + spanID.String() + "-" + flags.String()
		if got := string(hdrs[0].Value); got != wantTP {
			t.Fatalf("fallback traceparent=%q, want %q", got, wantTP)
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

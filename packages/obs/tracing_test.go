package obs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func withTestTracer(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(prev)
	})
	return exp
}

func TestTraceMiddlewareCreatesOTelServerSpanAndPropagates(t *testing.T) {
	exp := withTestTracer(t)
	incomingTP := "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	var ctxTraceID, ctxSpanID string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := TraceFromCtx(r.Context()); got != "0123456789abcdef0123456789abcdef" {
			t.Errorf("trace_id in ctx=%q", got)
		}
		ctxTraceID = TraceIDFromContext(r.Context())
		ctxSpanID = SpanIDFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	h := TraceMiddleware(next)
	req := httptest.NewRequest(http.MethodGet, "/ingest/ticks", nil)
	req.Header.Set(TraceparentHeader, incomingTP)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status=%d", rec.Code)
	}
	if rec.Header().Get(TraceHeader) != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("X-Trace-Id=%q", rec.Header().Get(TraceHeader))
	}
	if ctxTraceID != "0123456789abcdef0123456789abcdef" || ctxSpanID == "" {
		t.Fatalf("otel ctx trace=%q span=%q", ctxTraceID, ctxSpanID)
	}
	wantTPPrefix := "00-0123456789abcdef0123456789abcdef-"
	if got := rec.Header().Get(TraceparentHeader); len(got) < len(wantTPPrefix) || got[:len(wantTPPrefix)] != wantTPPrefix {
		t.Fatalf("response traceparent=%q", got)
	}
	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans=%d, want 1", len(spans))
	}
	sp := spans[0]
	if sp.Name != "HTTP GET /ingest/ticks" || sp.SpanKind != trace.SpanKindServer {
		t.Fatalf("span name/kind=%q/%v", sp.Name, sp.SpanKind)
	}
	if sp.SpanContext.TraceID().String() != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("span trace id=%s", sp.SpanContext.TraceID())
	}
	if sp.Parent.SpanID().String() != "0123456789abcdef" {
		t.Fatalf("parent span id=%s, want incoming traceparent span", sp.Parent.SpanID())
	}
}

func TestXTraceIDOnlyAlignsOTelTraceID(t *testing.T) {
	exp := withTestTracer(t)
	h := TraceMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set(TraceHeader, "abc123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans=%d", len(spans))
	}
	if spans[0].SpanContext.TraceID().String() != NormalizeTraceID("abc123") {
		t.Fatalf("trace id=%s, want %s", spans[0].SpanContext.TraceID(), NormalizeTraceID("abc123"))
	}
}

func TestStartLinkedSpanAndKafkaHeaderRoundTrip(t *testing.T) {
	exp := withTestTracer(t)
	base, parent := StartSpan(context.Background(), "batch.job", trace.SpanKindInternal,
		attribute.String("job", "sync"))
	linkCtx, upstream := StartSpan(context.Background(), "upstream.fetch", trace.SpanKindInternal)
	upstream.End()

	childCtx, child := StartLinkedSpan(base, "batch.publish", trace.SpanKindProducer,
		[]trace.Link{LinkFromContext(linkCtx)})
	child.End()
	parent.End()

	// 注入 Kafka 头并提取，确认 trace/span 上下文连贯
	hdrs := map[string]string{}
	InjectTraceContext(childCtx, hdrs)
	extracted := ExtractTraceContext(context.Background(), hdrs)
	if got := TraceIDFromContext(extracted); got != TraceIDFromContext(childCtx) {
		t.Fatalf("extracted trace id=%q, want %q", got, TraceIDFromContext(childCtx))
	}
	if got := SpanIDFromContext(extracted); got != SpanIDFromContext(childCtx) {
		t.Fatalf("extracted span id=%q, want %q", got, SpanIDFromContext(childCtx))
	}

	spans := exp.GetSpans()
	var childSpan *tracetest.SpanStub
	for i := range spans {
		if spans[i].Name == "batch.publish" {
			childSpan = &spans[i]
		}
	}
	if childSpan == nil {
		t.Fatalf("batch.publish span not found in %+v", spans)
	}
	if len(childSpan.Links) != 1 || childSpan.Links[0].SpanContext.SpanID() != upstream.SpanContext().SpanID() {
		t.Fatalf("links=%+v, want link to upstream span %s", childSpan.Links, upstream.SpanContext().SpanID())
	}
	if childSpan.Parent.SpanID() != parent.SpanContext().SpanID() {
		t.Fatalf("parent span id=%s, want %s", childSpan.Parent.SpanID(), parent.SpanContext().SpanID())
	}
}

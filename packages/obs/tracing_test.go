package obs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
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
	if got := rec.Header().Get("X-Trace-Id"); got != "" {
		t.Fatalf("must not emit legacy X-Trace-Id, got %q", got)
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

func TestLegacyXTraceIDOnlyIsIgnored(t *testing.T) {
	exp := withTestTracer(t)
	h := TraceMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("X-Trace-Id", "abc123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans=%d", len(spans))
	}
	if spans[0].SpanContext.TraceID().String() == NormalizeTraceID("abc123") {
		t.Fatalf("legacy X-Trace-Id must be ignored, got trace id=%s", spans[0].SpanContext.TraceID())
	}
	if got := rec.Header().Get("X-Trace-Id"); got != "" {
		t.Fatalf("must not emit legacy X-Trace-Id, got %q", got)
	}
	if got := TraceIDFromTraceparent(rec.Header().Get(TraceparentHeader)); got != spans[0].SpanContext.TraceID().String() {
		t.Fatalf("response traceparent=%q does not match span trace id %s", rec.Header().Get(TraceparentHeader), spans[0].SpanContext.TraceID())
	}
}

func TestWriteHTTPTraceHeadersCtxUsesSpanFlags(t *testing.T) {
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
			TraceID: traceID, SpanID: spanID, TraceFlags: tc.flags, Remote: true,
		})
		ctx := trace.ContextWithSpanContext(context.Background(), sc)
		h := http.Header{}
		WriteHTTPTraceHeadersCtx(h, ctx)
		if got := h.Get(TraceparentHeader); !strings.HasSuffix(got, tc.want) {
			t.Fatalf("%s: traceparent=%q, want suffix %q", tc.name, got, tc.want)
		}
	}
}

func TestTraceGinMiddlewareUsesRouteTemplateSpanName(t *testing.T) {
	gin.SetMode(gin.TestMode)
	exp := withTestTracer(t)
	r := gin.New()
	r.Use(TraceGinMiddleware())
	r.GET("/api/v1/quotes/:id", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	req := httptest.NewRequest(http.MethodGet, "/api/v1/quotes/123456", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status=%d", rec.Code)
	}
	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans=%d, want 1", len(spans))
	}
	if spans[0].Name != "HTTP GET /api/v1/quotes/:id" {
		t.Fatalf("span name=%q, want route template", spans[0].Name)
	}
}

func TestInitTracingLogsExporterInitErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol string
		endpoint string
		grpc     bool
	}{
		{"grpc", "grpc", "collector:4317", true},
		{"http", "http/protobuf", "collector:4318", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			prevLog := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
			t.Cleanup(func() { slog.SetDefault(prevLog) })
			t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", tc.endpoint)
			t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", tc.protocol)
			prevTP := otel.GetTracerProvider()
			t.Cleanup(func() { otel.SetTracerProvider(prevTP) })

			initErr := errors.New("exporter init failed: dial refused")
			if tc.grpc {
				orig := newOTLPTraceGRPC
				newOTLPTraceGRPC = func(context.Context) (sdktrace.SpanExporter, error) { return nil, initErr }
				t.Cleanup(func() { newOTLPTraceGRPC = orig })
			} else {
				orig := newOTLPTraceHTTP
				newOTLPTraceHTTP = func(context.Context) (sdktrace.SpanExporter, error) { return nil, initErr }
				t.Cleanup(func() { newOTLPTraceHTTP = orig })
			}

			shutdown := InitTracing(context.Background(), "test-svc")
			if err := shutdown(context.Background()); err != nil {
				t.Fatalf("shutdown: %v", err)
			}
			out := buf.String()
			if !strings.Contains(out, "failed to initialize OTLP") || !strings.Contains(out, "exporter init failed: dial refused") {
				t.Fatalf("expected structured init warning log, got %q", out)
			}
		})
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

func TestStartHTTPRequestLowercaseMapHeaders(t *testing.T) {
	exp := withTestTracer(t)
	raw := map[string][]string{
		"x-trace-id":  {"custom-id-1"},
		"traceparent": {"00-0123456789abcdef0123456789abcdef-fedcba9876543210-01"},
	}
	ctx, id, span := StartHTTPRequest(context.Background(), raw, http.MethodPost, "/v1/test")
	span.End()
	if id != "0123456789abcdef0123456789abcdef" || TraceFromCtx(ctx) != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("trace_id=%q ctx=%q, want traceparent trace_id", id, TraceFromCtx(ctx))
	}
	spans := exp.GetSpans()
	if len(spans) != 1 || spans[0].Parent.SpanID().String() != "fedcba9876543210" {
		t.Fatalf("expected parent span from lowercase traceparent, got %+v", spans)
	}
}

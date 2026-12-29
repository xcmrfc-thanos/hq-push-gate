// OpenTelemetry 追踪接入（规范见 docs/ops/observability/observability.md）：HTTP 入口 Span、Kafka 生产/消费上下文传播、
// 异步/批处理 Span Links 与 OTLP 导出初始化（Collector/Tempo 已由 deploy 提供）。
package obs

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/hqpush/gate/packages/obs"

// OTLP exporter 构造器（测试可替换以覆盖初始化失败路径）。
var (
	newOTLPTraceGRPC = func(ctx context.Context) (sdktrace.SpanExporter, error) {
		return otlptracegrpc.New(ctx)
	}
	newOTLPTraceHTTP = func(ctx context.Context) (sdktrace.SpanExporter, error) {
		return otlptracehttp.New(ctx)
	}
)

func init() {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))
}

// Tracer 返回共享 tracer（未初始化 SDK 时为 noop，安全无副作用）。
func Tracer() trace.Tracer { return otel.Tracer(tracerName) }

// InitTracing 初始化 OTel TracerProvider 与 W3C 传播器。
//   - OTEL_EXPORTER_OTLP_TRACES_ENDPOINT / OTEL_EXPORTER_OTLP_ENDPOINT 非空时启用 OTLP 导出：
//     OTEL_EXPORTER_OTLP_PROTOCOL=grpc 走 gRPC（默认判定 :4317），否则 HTTP/protobuf；
//   - 未配置端点时只注册 TracerProvider（不导出，避免连接错误），Span 仍可在单测/中间件生成；
//   - 返回 shutdown 函数，服务退出时调用以 flush 批量导出。
func InitTracing(ctx context.Context, service string) func(context.Context) error {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))
	if name := strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME")); name != "" {
		service = name
	}
	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", service))),
	}
	endpoint := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"))
	if endpoint == "" {
		endpoint = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	}
	if endpoint != "" {
		proto := strings.ToLower(strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL")))
		if proto == "grpc" || (proto == "" && strings.Contains(endpoint, ":4317")) {
			if exp, err := newOTLPTraceGRPC(ctx); err == nil {
				opts = append(opts, sdktrace.WithBatcher(exp))
			} else {
				slog.Warn("obs: failed to initialize OTLP gRPC trace exporter",
					"service", service, "endpoint", endpoint, "protocol", "grpc", "err", err)
			}
		} else {
			if exp, err := newOTLPTraceHTTP(ctx); err == nil {
				opts = append(opts, sdktrace.WithBatcher(exp))
			} else {
				slog.Warn("obs: failed to initialize OTLP HTTP trace exporter",
					"service", service, "endpoint", endpoint, "protocol", "http/protobuf", "err", err)
			}
		}
	}
	tp := sdktrace.NewTracerProvider(opts...)
	otel.SetTracerProvider(tp)
	return tp.Shutdown
}

// StartSpan 开启一个 OTel Span（kind 可传 trace.SpanKindServer/Client/Producer/Consumer/Internal）。
func StartSpan(ctx context.Context, name string, kind trace.SpanKind, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	return Tracer().Start(ctx, name, trace.WithSpanKind(kind), trace.WithAttributes(attrs...))
}

// StartLinkedSpan 开启带 Span Links 的 Span（异步批处理/多上游聚合场景关联多个 span）。
func StartLinkedSpan(ctx context.Context, name string, kind trace.SpanKind, links []trace.Link, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	opts := []trace.SpanStartOption{trace.WithSpanKind(kind), trace.WithAttributes(attrs...)}
	if len(links) > 0 {
		opts = append(opts, trace.WithLinks(links...))
	}
	return Tracer().Start(ctx, name, opts...)
}

// LinkFromContext 从另一条 context 提取 SpanContext 作为 Span Link（无效返回零值）。
func LinkFromContext(ctx context.Context) trace.Link {
	return trace.Link{SpanContext: trace.SpanContextFromContext(ctx)}
}

// TraceIDFromContext 返回 ctx 中 OTel Span 的 32 位 trace_id（无有效 span 返回空串）。
func TraceIDFromContext(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		return sc.TraceID().String()
	}
	return ""
}

// SpanIDFromContext 返回 ctx 中 OTel Span 的 16 位 span_id（无有效 span 返回空串）。
func SpanIDFromContext(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		return sc.SpanID().String()
	}
	return ""
}

// MapCarrier 通用字符串 map 传播载体（大小写不敏感读取，适配 Kafka headers / 自定义 carrier）。
type MapCarrier map[string]string

// Get 按大小写不敏感方式读取指定键的值，不存在返回空串。
func (c MapCarrier) Get(key string) string {
	if v, ok := c[key]; ok {
		return v
	}
	for k, v := range c {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

// Set 以小写键名写入传播字段。
func (c MapCarrier) Set(key, value string) { c[strings.ToLower(key)] = value }

// Keys 返回当前载体中的所有键名列表。
func (c MapCarrier) Keys() []string {
	out := make([]string, 0, len(c))
	for k := range c {
		out = append(out, k)
	}
	return out
}

// ExtractTraceContext 从 headers（如 Kafka 消息头）提取 W3C 上下文到 ctx。
func ExtractTraceContext(ctx context.Context, headers map[string]string) context.Context {
	return otel.GetTextMapPropagator().Extract(ctx, MapCarrier(headers))
}

// InjectTraceContext 将当前 ctx 的 W3C 上下文注入 headers map（返回同一 map）。
func InjectTraceContext(ctx context.Context, headers map[string]string) map[string]string {
	if headers == nil {
		headers = map[string]string{}
	}
	otel.GetTextMapPropagator().Inject(ctx, MapCarrier(headers))
	return headers
}

// remoteSpanContextFromTraceID 根据既有 X-Trace-Id 构造采样远程父 SpanContext，
// 使 OTel Span 的 trace_id 与既有日志/Kafka 链路 trace_id 对齐（32 位归一化）。
func remoteSpanContextFromTraceID(traceID string) (trace.SpanContext, bool) {
	tid, err := trace.TraceIDFromHex(NormalizeTraceID(traceID))
	if err != nil {
		return trace.SpanContext{}, false
	}
	sid, err := trace.SpanIDFromHex(newSpanID())
	if err != nil {
		return trace.SpanContext{}, false
	}
	return trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    tid,
		SpanID:     sid,
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	}), true
}

// headerMapCarrier 零拷贝包装 http.Header / map[string][]string，实现 OTel TextMapCarrier。
type headerMapCarrier map[string][]string

func (c headerMapCarrier) Get(key string) string {
	if vals := c[key]; len(vals) > 0 {
		return vals[0]
	}
	if vals := http.Header(c).Values(key); len(vals) > 0 {
		return vals[0]
	}
	for k, vals := range c {
		if len(vals) > 0 && strings.EqualFold(k, key) {
			return vals[0]
		}
	}
	return ""
}

func (c headerMapCarrier) Set(key, value string) { http.Header(c).Set(key, value) }

func (c headerMapCarrier) Keys() []string {
	out := make([]string, 0, len(c))
	for k := range c {
		out = append(out, k)
	}
	return out
}

// StartHTTPRequest 为入站 *http.Request 建立追踪上下文（TraceMiddleware / Gin 中间件共用）。
func StartHTTPRequest(rctx context.Context, headerTL map[string][]string, method, path string) (context.Context, string, trace.Span) {
	carrier := headerMapCarrier(headerTL)
	ctx := otel.GetTextMapPropagator().Extract(rctx, carrier)
	id := strings.TrimSpace(carrier.Get(TraceHeader))
	if id == "" {
		if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
			id = sc.TraceID().String()
		}
	}
	if id == "" {
		id = NewTraceID()
	}
	ctx = WithTrace(ctx, id)
	if !trace.SpanContextFromContext(ctx).IsValid() {
		if sc, ok := remoteSpanContextFromTraceID(id); ok {
			ctx = trace.ContextWithRemoteSpanContext(ctx, sc)
		}
	}
	ctx, span := StartSpan(ctx, "HTTP "+method+" "+path, trace.SpanKindServer,
		attribute.String("http.request.method", method),
		attribute.String("url.path", path),
	)
	return ctx, id, span
}

// WriteHTTPTraceHeadersCtx 按 ctx 中 trace_id 与当前 OTel span 写入响应头。
func WriteHTTPTraceHeadersCtx(h interface{ Set(string, string) }, ctx context.Context) {
	id := TraceFromCtx(ctx)
	if id == "" {
		id = TraceIDFromContext(ctx)
	}
	if id == "" {
		id = NewTraceID()
	}
	h.Set(TraceHeader, id)
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		h.Set(TraceparentHeader, "00-"+sc.TraceID().String()+"-"+sc.SpanID().String()+"-"+sc.TraceFlags().String())
	} else {
		h.Set(TraceparentHeader, TraceparentValue(id))
	}
}

// TraceGinMiddleware Gin 版入站追踪中间件（读取 X-Trace-Id/traceparent，开启 Server Span，响应回写头）。
func TraceGinMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		spanPath := c.FullPath()
		if spanPath == "" {
			spanPath = c.Request.URL.Path
		}
		ctx, _, span := StartHTTPRequest(c.Request.Context(), c.Request.Header, c.Request.Method, spanPath)
		defer span.End()
		WriteHTTPTraceHeadersCtx(c.Writer.Header(), ctx)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

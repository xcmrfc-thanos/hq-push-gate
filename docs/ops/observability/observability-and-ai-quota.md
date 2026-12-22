# 可观测性与 AI 配额运行时说明（Go OTel / Python JSON 日志 / 可信代理 / 每用户配额）

对应 `docs/13` §二「第三方/模型代理」与 §三「日志 / 链路追踪」缺口。

## 1. Go 服务 OpenTelemetry 接入

公共实现：`packages/obs/tracing.go`（依赖 `go.opentelemetry.io/otel` + SDK + OTLP gRPC/HTTP exporter，已离线锁定）。

- 服务启动调用 `obs.InitTracing(ctx, "<service>")`（六个 Go 服务均已接入）并 defer shutdown（3s 超时 flush）：
  - `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` / `OTEL_EXPORTER_OTLP_ENDPOINT` 非空时启用 OTLP 导出；
  - `OTEL_EXPORTER_OTLP_PROTOCOL=grpc` 或端点含 `:4317` 时用 gRPC，否则 HTTP/protobuf；
  - `OTEL_SERVICE_NAME` 可覆盖 resource `service.name`（默认服务名）；
  - 未配置端点时不导出（仍注册 SDK，便于单测/本地无 Collector 启动）。
- HTTP 入口：`obs.TraceMiddleware`（net/http）与 `obs.TraceGinMiddleware`（Gin，hq-gateway / notify / ingest-worker / quote-push / outbox-publisher / ws-gateway 均已挂载）：
  - 提取 W3C `traceparent`；仅 `X-Trace-Id` 时按归一化 32 位 trace_id 对齐 OTel trace；
  - 开启 `HTTP <method> <path>` Server Span，响应回写 `X-Trace-Id` + `traceparent`。
- Kafka：`packages/kafkax` 生产端 `PublishProto/PublishProtoBatch/PublishRaw` 开启 Producer Span，并将当前 OTel 上下文的 `traceparent` 与 `X-Trace-Id` 写入消息头；消费端 `ContextWithTrace` 从消息头提取 W3C 上下文（后续发布/处理 Span 自动成为子 Span）。
- Span Links：`obs.StartLinkedSpan(ctx, name, kind, []trace.Link{obs.LinkFromContext(otherCtx)}, attrs...)` 支持异步批处理/多上游聚合关联多个上游 Span。
- 依赖说明：离线环境 OTLP exporter 需要 `google.golang.org/grpc v1.85.0`（已锁定），未引入 Collector/Tempo 变更；部署侧需给 Go 服务注入 `OTEL_EXPORTER_OTLP_ENDPOINT`（Compose 已为 Flink 配置 `http://otel-collector:4317` + `grpc`，建议服务同样注入并设置 `OTEL_SERVICE_NAME`，属 infra/ci 范围）。

验证：`CGO_ENABLED=0 go test ./packages/obs ./packages/kafkax ./...`（含 Span 父子关系、traceparent 传播、Span Link、HTTP 响应头测试）。

## 2. ai-query Python 日志与追踪

- 结构化 JSON 日志：`ai-query/app/infrastructure/logging_setup.py`，输出 `ts/level/service/logger/msg/trace_id/span_id` + extra 字段/异常栈，默认启用；可用 `AI_QUERY_LOG_JSON=0` 关闭（默认开启）。
- 追踪：`ai-query/app/infrastructure/tracing.py`（离线环境未安装 OTel Python SDK，采用与 OTel 语义一致的轻量实现）：
  - `trace_middleware` 读取 `X-Trace-Id`/`traceparent`，生成 `http.ai_query` Server Span（含 `trace_id/span_id/parent_span_id/duration_ms/status/attributes/links` 的 JSON span 日志 `event=span`），响应回写 `X-Trace-Id` + `traceparent`（使用本次 Span 的 span-id）；
  - LLM 客户端调用包在 `llm.complete` Client Span 内，并把 `X-Trace-Id` + `traceparent` 透传到上游 LLM；
  - 支持 `SpanLink`（`start_span(..., links=[SpanLink.from_span(parent, ...)])`）；后续接入 OTel SDK 时只需替换导出器。
- 验证：`cd ai-query && python3 -m pytest`（含 JSON 日志字段、span/links、traceparent 解析与回写测试）。

## 3. 可信代理与 IP 限流（防 XFF 伪造）

实现：`ai-query/app/infrastructure/trusted_proxy.py`，接入 `trace_middleware` 与路由 `_client_ip`。

| 环境变量 | 默认 | 说明 |
|---|---|---|
| `HQ_TRUSTED_PROXIES` | `127.0.0.1,::1` | 逗号分隔的 IP/CIDR/主机名（APISIX/网关地址/集群 Pod CIDR），仅直连对端可信时才采信 `X-Forwarded-For` 与身份头/JWT |
| `HQ_USER_HEADER` | `X-User-Id` | 网关/biz-service 注入的可信用户 ID 头（仅可信来源；仅接受 `[A-Za-z0-9_-]{1,64}`） |
| `HQ_JWT_SECRET` | 空 | 配置后校验 Bearer JWT HS256 签名、`typ=access`、`exp` 与 `uid` claim；未配置时仅在可信代理来源下接受 `uid` claim（由上游网关完成验签） |

`X-Forwarded-For` 解析口径：从右向左剥离可信代理，取第一个不可信地址作为客户端 IP；直连对端不可信时完全忽略 XFF。部署侧需按实际 APISIX/入口网段配置 `HQ_TRUSTED_PROXIES`（属 infra 配置，不能使用默认值上生产）。

## 4. LLM 配额（全局 / 每 IP / 每用户）

`ai-query` `Quota`（`app/infrastructure/llm_gateway.py`）在每次 LLM 调用前按 CST 日界计数（Redis 键 + 进程内降级）：

| 环境变量 | 默认 | 说明 |
|---|---|---|
| `LLM_DAILY_GLOBAL` | `2000` | 全局日请求上限（0 不限） |
| `LLM_DAILY_PER_IP` | `50` | 每客户端 IP 日上限（使用可信代理解析后的 IP） |
| `LLM_DAILY_PER_USER` | `100` | **每用户**日上限（使用可信来源的 `X-User-Id` 或 JWT `uid` claim，0 不限） |

- Redis 键：`llm:quota:global:{YYYYMMDD}`、`llm:quota:ip:{ip}:{YYYYMMDD}`、`llm:quota:user:{uid}:{YYYYMMDD}`，TTL 至 CST 次日零点；
- 超限返回 HTTP 429 + `code=42901` + `Retry-After`（距 CST 午夜秒数）；用户换 IP 仍受每用户额度约束；
- 无可信身份时（未经过可信代理/无证书）不触发每用户额度，仅受全局与 IP 约束；
- 已知局限：Redis 不可用时退化为单副本进程内计数（多副本额度会随副本数放大，沿用原口径）。

验证：`cd ai-query && python3 -m pytest app/tests/test_runtime_observability.py` 覆盖 XFF 伪造/可信链、身份头/JWT 签名、按用户配额与换 IP 仍受限、trace 透传到 LLM 上游。

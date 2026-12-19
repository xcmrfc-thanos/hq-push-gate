# 服务结构化 JSON 日志现状与收口（docs/13 §三 日志）

## 现状

| 服务/组件 | 格式 | trace_id 注入 | 状态 |
|---|---|---|---|
| Go：hq-gateway / ingest-worker / notify / outbox-publisher / quote-push / ws-gateway | `log/slog` JSON 到 stdout（`packages/obs.NewLogger`） | HTTP 中间件 + Kafka headers 写入 ctx，`obs.LoggerWithTrace` 输出 `trace_id`；OTel Span 同时存在（`packages/obs/tracing.go`） | ✅ 已满足 |
| Python：ai-query | `ai-query/app/infrastructure/logging_setup.py` 输出单行 JSON（`ts/level/service/logger/msg/trace_id/span_id` + extra/exc；Span 事件 `event=span`） | `trace_middleware`/contextvars 贯穿 asyncio 与 LLM 上游 | ✅ 本次补齐（`AI_QUERY_LOG_JSON=0` 可临时关闭） |
| Flink | log4j2 `JsonTemplateLayout` + MDC `trace_id`（已有 Kafka headers→proto） | 已由 4d 接线 | ✅ 既有 |
| Java：biz-service | 默认 Spring Boot 文本日志（logback console pattern） | `TraceFilter` 已写 MDC `trace_id` | ✗ 待 biz-security/obs 协同（runtime 文件范围不含 `services/biz-service/**`） |

## biz-service JSON 日志协同建议（交付 biz-security/obs）

在 `services/biz-service/pom.xml` 增加 `net.logstash.logback:logstash-logback-encoder`，并用 logback JSON encoder 输出：

```xml
<!-- services/biz-service/src/main/resources/logback-spring.xml（建议由 biz-security 落地） -->
<configuration>
  <appender name="JSON" class="ch.qos.logback.core.ConsoleAppender">
    <encoder class="net.logstash.logback.encoder.LogstashEncoder">
      <includeMdcKeyName>trace_id</includeMdcKeyName>
      <fieldNames><timestamp>ts</timestamp><message>msg</message></fieldNames>
    </encoder>
  </appender>
  <root level="INFO"><appender-ref ref="JSON"/></root>
</configuration>
```

- 输出字段与 Go/Python 对齐：`ts/level/logger/msg/trace_id/service`（`service` 可加自定义字段 `biz-service`）；
- `TraceFilter` 已在请求结束 `MDC.remove("trace_id")`，不会串号；OpenTelemetry Java Agent 可在后续基础设施阶段接入以生成完整 Span（当前 HTTP traceparent 透传已具备）。

## 验证

- Go：`CGO_ENABLED=0 go test ./packages/obs ./...`；
- Python：`cd ai-query && python3 -m pytest app/tests/test_runtime_observability.py`（JSON 字段与 trace_id/span_id）。

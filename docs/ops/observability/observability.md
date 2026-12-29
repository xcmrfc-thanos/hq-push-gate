# 可观测性、链路追踪与告警总览

> 日志采集与 JSON 日志规范：[loki.md](loki.md)；外网拨测：[probes.md](probes.md)；前端 RUM：[rum.md](rum.md)；状态页：[status-page.md](status-page.md)；值班分级与止损：[oncall.md](../runbooks/oncall.md)、[stop-loss.md](../runbooks/stop-loss.md)。

## 1. 组件清单

| 能力 | Compose（`--profile obs`） | K8s 清单 | 配置 |
|---|---|---|---|
| 指标 | Prometheus `23007` | 外部 HA Prometheus / Operator | `deploy/observability/prometheus.yml`、`deploy/observability/prometheus/rules/*.yml` |
| 告警路由 | Alertmanager `23009` | 外部 Alertmanager | `deploy/observability/alertmanager/alertmanager.yml` |
| 看板 | Grafana `23008` | `40-stateful/observability-grafana.yaml`（`configMapGenerator` 注入仪表盘） | `deploy/observability/grafana/` |
| 日志 | Loki `23037` + Alloy `23038` | `40-obs-local/observability-loki.yaml`（本地单节点） + `40-stateful/observability-alloy.yaml` | `deploy/observability/loki/`、`deploy/observability/alloy/` |
| 链路 | Tempo `23036` + OTel Collector `23034/23035` | `40-obs-local/otel-tempo.yaml`（仅 `dev-desktop` 引用） | `deploy/observability/tempo/`、`deploy/observability/otel-collector/` |
| Kafka 指标 | `kafka-exporter:v1.12.0` `23033` | `40-stateful/kafka-exporter.yaml` | — |
| 拨测 | blackbox-exporter `23039` | `40-stateful/observability-blackbox.yaml` | `deploy/observability/blackbox/` |
| RUM | 内置于 `hq-gateway` `23021`（`POST /api/v1/rum`） | `20-workloads/ns-realtime.yaml`（`hq-gateway`） | `services/hq-gateway/` |
| 主机指标 | node-exporter `23042` | `40-stateful/observability-node-exporter.yaml` | — |
| 状态页 | status-page `23040`（`--profile status`） | `50-edge/status-page.yaml` | `deploy/status-page/` |

> **K8s 清单分层**：`40-obs-local/` 仅包含单节点本地后端（`otel-tempo.yaml` 与 `observability-loki.yaml`），仅供 `overlays/dev-desktop` 引用；`40-stateful/` 包含采集器、看板、拨测与生产有状态 CR，其 Grafana 仪表盘通过 `configMapGenerator` 从 `deploy/observability/grafana/dashboards/*.json` 自动生成，渲染须带 `--load-restrictor=LoadRestrictionsNone`。

## 2. 告警规则（4 份拆分文件）

规则位于 `deploy/observability/prometheus/rules/`：

| 文件 | 告警组 | 核心告警 |
|---|---|---|
| `edge-and-availability.yml` | `hq-availability`、`hq-edge-sli`、`hq-probes`、`hq-rum` | `ServiceDown`、`Api5xxErrorRateHigh/Critical`、`ApiLatencyP99High/Critical`、`ProbeFailing/Critical`、`ProbeLatencyHigh`、`ProbeTLSExpiringSoon`、RUM 错误率与 JS 报错 |
| `pipeline-and-alerts.yml` | `hq-alert-reliability`、`hq-pipeline`、`hq-resilience`、`hq-backpressure` | `DeadLetterGrowing`、`NotifyRetryBacklog`、`AlertOfflineBacklog`、`NotifyEndpointDegraded`、`OutboxPublishFailing`、`OutboxDeadEvents`、`IngestWriteErrors`、`WsStaleMessagesSurge`、`WsAckForwardFailing`、`QuotePushStalled`、`WsConnectionsRejectedSurge`、`CircuitBreakerOpen/HalfOpenStuck`、`ResilienceTimeoutsHigh`、`QuotePushQueueBacklog`、`TickE2ELatencyHigh`、`WsSlowConsumerDropSpike`、LLM 上游请求/延迟告警（`LlmUpstreamLatencyP95High` 等） |
| `platform-and-capacity.yml` | `hq-infra-capacity`、`hq-certificates`、`hq-backup`、`hq-cost-budget` | `NodeDiskSpaceLow/Critical`、`NodeInodeUsageHigh`、`PvcUsageHigh`、`ObservabilityComponentDown`、`CertificateExpiringSoon/Critical`、`CertificateNotReady`、`CertManagerAbsent`、`BackupJobFailed`、`BackupCronJobStale/Suspended`、`CnpgBackupFailed/Missing`、`HqNamespaceQuotaHigh` |
| `streaming-infra.yml` | `hq-flink`、`hq-kafka` | `FlinkCheckpointFailing`、`FlinkJobRestarting`、`FlinkBackpressureHigh`、`FlinkBusyHigh`、`FlinkJobDown`、`KafkaExporterDown`、`KafkaConsumerLagHigh/Critical/Growing`、`KafkaUnderReplicatedPartitions`、`KafkaOfflinePartitions`（`kafka_topic_partition_leader == -1`） |

运行时版本基线：Flink `2.3.1`（Prometheus reporter `:9250/metrics`）、`danielqsj/kafka-exporter:v1.12.0`（`:9308/metrics`）。

## 3. 核心业务指标对照

| 领域 | 指标 | 出处 |
|---|---|---|
| `notify`（含内置 Outbox relay） | `notify_alert_events_total`、`notify_dead_letters_total`、`notify_retries_total`、`notify_alert_offline_total`、`notify_channel_sent_total`、`notify_channel_failed_total`、`notify_channel_retries_total`、`notify_channel_degraded_total`、`notify_skipped_quiet_hours_total`、`notify_endpoint_degraded_total`、`notify_dispatch_queue_full_total`、`notify_alert_record_cleanup_total`、`notify_send_log_cleanup_total`、`outbox_published_total`、`outbox_publish_failures_total`、`outbox_dead_total`、`outbox_stale_write_total`、`outbox_cleanup_deleted_total` | `services/notify/` |
| `ai-query` / LLM | `llm_upstream_requests_total`、`llm_upstream_seconds` | `services/ai-query/` |
| `market-worker`（推送 / 入库 / 归档） | `quote_push_ticks_consumed_total`、`quote_push_ws_push_messages_total`、`quote_push_snapshot_errors_total`、`quote_push_route_errors_total`、`quote_push_klines_consumed_total`、`quote_push_kline_ws_push_total`、`quote_push_queue_depth`、`quote_push_merged_ticks_total`、`quote_push_tick_e2e_latency_ms`、`ingest_ticks_consumed_total`、`ingest_ticks_written_total`、`ingest_kline_consumed_total`、`ingest_kline_written_total`、`ingest_alert_events_consumed_total`、`ingest_alert_events_written_total`、`ingest_write_errors_total` | `services/market-worker/` |
| `ws-gateway` | `ws_connections`、`ws_connection_limit`、`ws_connections_rejected_total`、`ws_quote_frames_total`、`ws_kline_frames_total`、`ws_alert_pushes_total`、`ws_stale_messages_total`、`ws_slow_consumer_drops_total`、`ws_push_e2e_latency_ms`、`ws_acks_forwarded_total`、`ws_acks_failed_total`、`ws_pings_sent_total` | `services/ws-gateway/` |
| `hq-gateway`（含内置 RUM） | `hq_gateway_ticks_accepted_total`、`hq_gateway_ticks_rejected_total`、`rum_page_loads_total`、`rum_page_load_seconds`、`rum_first_screen_seconds`、`rum_js_errors_total`、`rum_api_failures_total`、`rum_events_total`、`rum_events_rejected_total` | `services/hq-gateway/` |
| 通用熔断与韧性 | `hq_resilience_state`、`hq_resilience_calls_total`、`hq_resilience_duration_seconds` | `packages/resilience/` |
| 边缘与流组件 | `apisix_http_status`、`apisix_http_latency`、`kafka_consumergroup_lag`、`flink_jobmanager_job_*`、`flink_taskmanager_job_*` | APISIX / kafka-exporter `v1.12.0` / Flink `2.3.1` |

## 4. 全链路 OpenTelemetry 追踪（纯 W3C `traceparent`）

全栈统一使用标准 W3C **`traceparent`** 头（`00-<32hex trace_id>-<16hex span_id>-<2hex flags>`）传播上下文：

- **Go 服务（`packages/obs/tracing.go` + `packages/kafkax`）**：
  - 启动调用 `obs.InitTracing(ctx, "<service>")`；当设置 `OTEL_EXPORTER_OTLP_ENDPOINT`（或 `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`）时启用 OTLP 导出（`:4317` / `grpc` 或 HTTP/protobuf）。
  - HTTP 中间件与 Kafka 生产/消费自动提取与注入 W3C `traceparent`，支持 `obs.StartLinkedSpan` 异步批处理关联。
- **Java 服务（`biz-service` / `flink`）**：
  - HTTP 入口与 Flink Kafka source/sink 透传 W3C `traceparent` 并写入 MDC `trace_id`。
- **Python `ai-query`（OTLP/HTTP JSON 导出器）**：
  - `services/ai-query/app/infrastructure/otlp_exporter.py` 提供轻量零重依赖 OTLP/HTTP Span 导出器，在 K8s 中通过 `10-config/infra.yaml` 统一注入 `OTEL_EXPORTER_OTLP_ENDPOINT: http://otel-collector.ns-infra.svc:4318` 与 `OTEL_EXPORTER_OTLP_PROTOCOL: http/json`（Go 与 `biz-service` 使用 `:4317` `grpc`），读取 `OTEL_SERVICE_NAME`、`OTEL_EXPORTER_OTLP_TIMEOUT`（默认 `2.0s`）。未设置端点时静默跳过导出，不影响服务启动。
  - LLM 客户端调用自动透传 `traceparent` 至上游模型服务。

## 5. Grafana 管理员口令（禁止硬编码）

- **Compose**：`GF_SECURITY_ADMIN_PASSWORD` 为空时启动 Grafana 会 fail-fast 退出。
- **K8s**：`40-stateful/observability-grafana.yaml` 通过 `secretKeyRef: { name: grafana-admin, key: admin-password }` 注入，`optional: false`；部署前由流水线创建：
  ```bash
  kubectl -n ns-infra create secret generic grafana-admin \
    --from-literal=admin-password='<strong-password>'
  ```

## 6. 启动与校验

```bash
export GF_SECURITY_ADMIN_PASSWORD='<strong-password>'
docker compose -f deploy/docker-compose.yml --profile obs up -d
promtool check config deploy/observability/prometheus.yml
promtool check rules deploy/observability/prometheus/rules/*.yml
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/40-stateful >/dev/null
```

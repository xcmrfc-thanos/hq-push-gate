# 可观测性与告警总览

> 范围：指标采集、告警规则、Grafana 安全配置与指标名核对（P0-4）。
> 日志：`docs/ops/loki.md`；外部拨测：`docs/ops/probes.md`；前端 RUM：`docs/ops/rum.md`；
> 告警分级/升级：`docs/ops/oncall.md`；止损：`docs/ops/stop-loss.md`。

## 1. 组件清单

| 能力 | Compose（`--profile obs`） | K8s（`deploy/k8s/40-stateful/`） | 配置 |
|---|---|---|---|
| 指标 | Prometheus `23007` | 生产 Prometheus/Operator（外部） | `observability/prometheus.yml`、`observability/prometheus/rules.yml` |
| 告警路由 | Alertmanager `23009` | 生产 Alertmanager（外部） | `observability/alertmanager/alertmanager.yml` |
| 看板 | Grafana `23008` | `observability-grafana.yaml`（`ns-infra`） | `observability/grafana/provisioning/` |
| 日志 | Loki `23037` + Alloy `23038` | `observability-loki.yaml` + `observability-alloy.yaml` | `observability/loki/`、`observability/alloy/` |
| 链路 | Tempo `23036` + OTel Collector `23034/23035` | `otel-tempo.yaml` | `observability/tempo/`、`observability/otel-collector/` |
| 拨测 | blackbox-exporter `23039` | `observability-blackbox.yaml` | `observability/blackbox/` |
| RUM | `rum-collector` `23043` | `observability-rum-collector.yaml` | `services/rum-collector/` |
| 主机指标 | node-exporter `23042` | `observability-node-exporter.yaml` | — |
| 状态页（可选） | status-page `23040`（`--profile status`） | `50-edge/status-page.yaml`（infra） | `deploy/status-page/` |

## 2. 告警规则分组

`observability/prometheus/rules.yml` 现有告警组：

| 组 | 告警 | 数据源 | 说明 |
|---|---|---|---|
| `hq-availability` | `ServiceDown` | `up` | 8 个业务服务任一不可抓取 >1m |
| `hq-edge-sli` | `Api5xxErrorRateHigh/Critical`、`ApiLatencyP99High/Critical` | APISIX `apisix_http_status` / `apisix_http_latency` | 公网入口 5xx 比例、P99 延迟（毫秒） |
| `hq-infra-capacity` | `NodeDiskSpaceLow/Critical`、`NodeInodeUsageHigh`、`PvcUsageHigh`、`ObservabilityComponentDown` | node-exporter / kubelet / 各观测组件 `up` | 磁盘、inode、PVC 水位与观测组件可达性 |
| `hq-certificates` | `CertificateExpiringSoon`（<14d）、`CertificateExpiringCritical`（<3d）、`CertificateNotReady`、`CertManagerAbsent` | cert-manager `certmanager_certificate_expiration_timestamp_seconds`、`certmanager_certificate_ready_status`、`up{job="cert-manager"}` | 依赖 infra 部署 cert-manager 与 Prometheus 抓取 `:9402/metrics`（表达式对齐 docs/ops/cert-tls.md §3） |
| `hq-backup` | `BackupJobFailed`、`BackupCronJobStale`、`BackupCronJobSuspended`、`CnpgBackupFailed`、`CnpgBackupMissing` | kube-state-metrics `kube_job_failed`/`kube_job_status_failed`、`kube_cronjob_status_last_successful_time`；CNPG `cnpg_collector_*` | 对齐 docs/ops/backup-restore.md §5；`backup-logical` CronJob 在 ns-infra |
| `hq-cost-budget` | `HqNamespaceQuotaHigh`（预算类规则待云账单/Kubecost 指标接入后启用） | kube-state-metrics `kube_resourcequota` | 配额水位 >80%；标签口径见 docs/ops/security-context.md §5 |
| `hq-alert-reliability` | `DeadLetterGrowing`、`NotifyRetryBacklog`、`AlertOfflineBacklog` | notify Go 指标 | 死信/重试/离线积压 |
| `hq-pipeline` | `OutboxPublishFailing`、`OutboxDeadEvents`、`IngestWriteErrors`、`WsStaleMessagesSurge`、`WsAckForwardFailing`、`QuotePushStalled`、`WsConnectionsRejectedSurge` | 各服务 Go 指标 | 链路健康 |
| `hq-resilience` | `CircuitBreakerOpen`、`CircuitBreakerHalfOpenStuck`、`ResilienceTimeoutsHigh` | `hq_resilience_state`、`hq_resilience_calls_total`（packages/resilience） | 依赖熔断/超时（PG/Redis/Kafka） |
| `hq-flink` | `FlinkCheckpointFailing`、`FlinkJobRestarting`、`FlinkBackpressureHigh`、`FlinkBusyHigh`、`FlinkJobDown` | Flink Prometheus reporter | 检查点/重启/背压 |
| `hq-kafka` | `KafkaExporterDown`、`KafkaConsumerLagHigh/Critical/Growing`、`KafkaUnderReplicatedPartitions`、`KafkaOfflinePartitions` | kafka-exporter | 消费 lag 与副本健康 |
| `hq-probes` | `ProbeFailing`、`ProbeFailingCritical`、`ProbeLatencyHigh`、`ProbeTLSExpiringSoon` | blackbox-exporter | 公网多点拨测（docs/ops/probes.md） |
| `hq-rum` | （见 `docs/ops/rum.md`）RUM 错误率/JS 报错 | rum-collector | 前端真实用户体验 |

## 3. 指标名核对（2026-12 全量审计）

### 3.1 已核对存在（代码/配置出处）

| 告警使用指标 | 出处 | 结论 |
|---|---|---|
| `notify_dead_letters_total`、`notify_retries_total`、`notify_alert_events_total` | `services/notify/cmd/notify/main.go` `metrics.Counter(...)` | ✅ 名称一致 |
| `notify_alert_offline_total` | `services/notify/internal/application/inbox.go` | ✅ |
| `notify_channel_sent_total`、`notify_channel_failed_total` 等 | `services/notify/internal/application/dispatcher.go` | ✅（当前未告警，可用于后续渠道 SLI） |
| `outbox_published_total`、`outbox_publish_failures_total`、`outbox_dead_total`、`outbox_cleanup_deleted_total` | `services/outbox-publisher/cmd/outbox-publisher/main.go` | ✅ |
| `ingest_ticks_consumed_total`、`ingest_ticks_written_total`、`ingest_write_errors_total` | `services/ingest-worker/cmd/ingest-worker/main.go` | ✅ |
| `ws_connections`、`ws_quote_frames_total`、`ws_alert_pushes_total`、`ws_kline_frames_total`、`ws_stale_messages_total`、`ws_acks_forwarded_total`、`ws_acks_failed_total` | `services/ws-gateway/cmd/ws-gateway/main.go` | ✅ |
| `quote_push_ticks_consumed_total`、`quote_push_ws_push_messages_total`、`quote_push_snapshot_errors_total`、`quote_push_route_errors_total`、`quote_push_klines_consumed_total`、`quote_push_kline_ws_push_total` | `services/quote-push/cmd/quote-push/main.go` | ✅ |
| `ws_connections_rejected_total`、`ws_connection_limit`、`ws_pings_sent_total` | runtime 分支 `services/ws-gateway/cmd/ws-gateway/main.go` | ✅（集成 runtime 后可用；`WsConnectionsRejectedSurge`） |
| `hq_resilience_state`、`hq_resilience_calls_total`、`hq_resilience_duration_seconds` | runtime 分支 `packages/resilience/resilience.go`（`hq_resilience_state`：0=closed/1=half_open/2=open） | ✅（集成 runtime 后可用；`hq-resilience` 告警组） |
| `notify_alert_record_cleanup_total`、`notify_send_log_cleanup_total` | runtime 分支 `services/notify/cmd/notify/main.go` | ✅（保留期清理计数） |
| `hq_gateway_ticks_accepted_total`、`hq_gateway_ticks_rejected_total` | `services/hq-gateway/internal/application/ingest.go` | ✅（看板使用；当前无阈值告警） |
| `apisix_http_status`、`apisix_http_latency` | APISIX Prometheus 插件（`deploy/apisix/config.yaml` 已启用） | ✅（延迟单位毫秒；`code` 为状态码标签） |
| `node_filesystem_*`、`node_filesystem_files*` | node-exporter（Compose `node-exporter` / K8s `observability-node-exporter.yaml`） | ✅（需 Prometheus 抓取 job） |
| `kubelet_volume_stats_used_bytes`、`kubelet_volume_stats_capacity_bytes` | kubelet / cAdvisor（Prometheus 采集） | ✅（生产 K8s 需开启 kubelet 指标抓取） |
| `certmanager_certificate_expiration_timestamp_seconds`、`certmanager_certificate_ready_status` | cert-manager 内置指标（infra 侧部署 cert-manager）；`observability/prometheus.yml` 已加 job `cert-manager`（`:9402`） | ✅ 规则按官方指标名编写；未部署 cert-manager/未抓取时由 `CertManagerAbsent` 提示 |
| `kube_job_failed`、`kube_job_status_failed`、`kube_cronjob_status_last_successful_time`、`kube_cronjob_spec_suspend` | kube-state-metrics 标准指标 | ✅ 规则同时对 `kube_job_failed`/`kube_job_status_failed` 做兼容 |
| `cnpg_collector_last_failed_backup_timestamp_seconds`、`cnpg_collector_last_available_backup_timestamp_seconds` | CloudNativePG 1.26 导出器（`:9187/metrics`） | ⚠️ 按 infra 文档口径编写；上架前用 `curl :9187/metrics | grep cnpg_collector` 核对 |
| `kube_resourcequota` | kube-state-metrics 标准指标 | ✅ 配额水位告警；K8s 需部署 kube-state-metrics |
| `kafka_consumergroup_lag`、`kafka_topic_partition_under_replicated_partition` | kafka-exporter v1.9.0 | ✅ |
| `kafka_controller_kafkacontroller_offline_partitions_count` / `kafka_controller_kafkacontroller_offlinepartitionscount` | kafka-exporter 不同版本命名变体 | ⚠️ 已用 `or` 同时兼容两种命名，联调时以实际 `/metrics` 为准 |
| `flink_jobmanager_job_numberOfFailedCheckpoints` / `flink_jobmanager_job_numCheckpointsFailed`、`flink_jobmanager_job_numRestarts`、`flink_taskmanager_job_task_backPressuredTimeMsPerSecond`、`flink_taskmanager_job_task_busyTimeMsPerSecond` | Flink 1.20 Prometheus reporter（`FLINK_PROPERTIES` 启用） | ⚠️ 规则已用 `or` 兼容 checkpoint 两个命名；需在 Flink 运行时核对实际指标名（docs/13 仍标记“需联调核对”） |

### 3.2 已知缺口（需服务代码或外部组件补齐，不在本次观测配置范围）

1. **Go 服务级 HTTP 错误率/延迟直方图缺失**：`packages/obs` 只提供 `/healthz`、`/readyz`、`/metrics` 与业务 Counter，没有通用 HTTP 请求中间件指标。当前 `hq-edge-sli` 用 APISIX 边缘指标覆盖公网 API；内部服务间调用与 WS 的延迟尚无直方图。后续需在 `packages/obs` 增加 `http_server_request_duration_seconds`/`http_server_requests_total` 并在各服务 Gin 链挂载后，再把 `hq-edge-sli` 扩到服务级。
2. **biz-service `/actuator/prometheus` 依赖缺失**：`services/biz-service/pom.xml` 仅引入 `spring-boot-starter-actuator`，未引入 `micrometer-registry-prometheus`；Spring Boot 3.5 下 `/actuator/prometheus` 会被暴露但无 Prometheus 注册表（或 404），可能导致 `up{job="biz-service"}` 长期为 0 并误触发 `ServiceDown`。需在 biz-service 增加 `io.micrometer:micrometer-registry-prometheus`（runtime）依赖，或临时把 Prometheus job 的 `metrics_path` 指向可用的 `/actuator/health`（不建议作为长期方案）。
3. **ai-query 指标**：仅有 `llm_upstream_requests_total`/`llm_upstream_seconds` 与 `/metrics`，无 HTTP 层错误率/延迟；同上。
4. **Java/Python 文本日志**：Loki 可检索但字段未结构化；Go/Flink 已是 JSON 日志。
5. **生产 Alertmanager Webhook**：`observability/alertmanager/alertmanager.yml` 仍为本地占位 URL，需按环境注入真实通知渠道（钉钉/企微/PagerDuty）。
6. **Flink/kafka-exporter 指标名**：需在真实 Flink 1.20 / kafka-exporter v1.9.0 运行时用 `curl :9250/metrics` / `:9308/metrics` 再做一次抓取核对（当前规则已做兼容写法）。
7. **Cost/预算指标**：`hq-cost-budget` 的预算类规则需接入云账单导出或 Kubecost/OpenCost 指标后再按实际名启用（占位指标见规则内注释）。
8. **cert-manager 指标抓取**：Compose 默认 job 指向 `host.docker.internal:9402`（本地通常无 cert-manager，`CertManagerAbsent` 为 info）；K8s 生产需由 Prometheus Operator/配置抓取 `cert-manager` 命名空间 Service `:9402/metrics`。

## 4. Grafana 管理员口令（禁止硬编码）

- **Compose**：`deploy/docker-compose.yml` 的 `grafana` 使用 `GF_SECURITY_ADMIN_PASSWORD: ${GF_SECURITY_ADMIN_PASSWORD:-}`，
  `docker compose config` / `make up` 等未启用 obs profile 的命令不再强制该变量；仅当 `--profile obs` 真正启动 grafana 时，
  entrypoint 校验变量非空，缺失即 fail-fast 退出（不会回落默认 admin 口令）。启动前在 `.env` 或 shell 注入：
  ```bash
  export GF_SECURITY_ADMIN_PASSWORD='<strong-password>'
  docker compose -f deploy/docker-compose.yml --profile obs up -d grafana
  ```
- **K8s**：`deploy/k8s/40-stateful/observability-grafana.yaml` 不再在清单内置空 Secret，仅通过
  `secretKeyRef: { name: grafana-admin, key: admin-password }`（`optional: false`）注入；
  Secret 未创建时 Grafana Pod 无法启动（不会回落默认口令）。部署前由流水线创建：
  ```bash
  kubectl -n ns-infra create secret generic grafana-admin \
    --from-literal=admin-password='<strong-password>'
  ```
- 同时关闭 `GF_USERS_ALLOW_SIGN_UP`（`false`）。

## 5. 启动与验证

```bash
# Compose obs 栈（含 Loki/Alloy/blackbox/rum/node-exporter）
export GF_SECURITY_ADMIN_PASSWORD='<strong-password>'
docker compose -f deploy/docker-compose.yml --profile obs up -d
docker compose -f deploy/docker-compose.yml --profile obs config >/dev/null  # 语法校验

# Prometheus 规则校验（如本地有 promtool）
promtool check config observability/prometheus.yml
promtool check rules observability/prometheus/rules.yml
```

K8s：`kubectl apply -k deploy/k8s/40-stateful`；`promtool` 或 Prometheus Operator 的
`PrometheusRule` 校验规则后上线。Grafana 数据源 provision 指向
`prometheus.ns-infra.svc.cluster.local:9090`、`loki.ns-infra.svc.cluster.local:3100`、
`tempo.ns-infra.svc.cluster.local:3200`。

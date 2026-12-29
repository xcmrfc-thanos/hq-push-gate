# 日志采集与结构化 JSON 日志（Loki + Grafana Alloy）

> 日志平面职责固定为 **Loki 存储/检索 + Grafana 统一入口**；指标由 Prometheus 承载，链路追踪由 Tempo 承载。

## 1. 组件与端口

| 组件 | Compose（`--profile obs`） | K8s 位置 | 说明 |
|---|---|---|---|
| Loki | `23037 -> 3100` | `40-obs-local/observability-loki.yaml`（仅 `dev-desktop`） | 单节点文件存储，保留期默认 **14 天（336h）**；生产对接外部 HA Loki |
| Alloy | `23038 -> 12345`（UI） | `40-stateful/observability-alloy.yaml`（DaemonSet） | 按 `NODE_NAME`（`spec.nodeName`）仅采集本节点 Pod stdout+stderr，经 `infra-endpoints.LOKI_PUSH_URL` 推送 Loki |
| Grafana 数据源 | `23008 -> 3000` | `40-stateful/observability-grafana.yaml` | 自动加载 `Loki` 数据源（uid `hq-loki`） |

配置文件：`deploy/observability/loki/loki.yml`、`deploy/observability/alloy/config.alloy`、`deploy/observability/alloy/config-k8s.alloy`、`deploy/observability/grafana/provisioning/datasources/loki.yml`。

## 2. 跨语言结构化 JSON 日志规范

全部后端服务统一向 stdout 输出单行 JSON，并通过 W3C `traceparent` 关联 `trace_id`：

| 服务/组件 | 格式与实现 | `trace_id` 注入 |
|---|---|---|
| Go 全系（`hq-gateway` / `ingest-worker` / `notify` / `outbox-publisher` / `quote-push` / `ws-gateway` / `rum-collector`） | `log/slog` JSON（`packages/obs` 的 `NewLogger`） | HTTP 中间件与 Kafka headers 写入 ctx，输出 `trace_id` 与 OTel Span |
| Python：`ai-query` | `services/ai-query/app/infrastructure/logging_setup.py`（`ts/level/service/logger/msg/trace_id/span_id` + extra/exc；`AI_QUERY_LOG_JSON=0` 可临时关闭） | contextvars 贯穿 asyncio 与 LLM 上游 |
| Java：`biz-service` | `logback-spring.xml` + `JsonLogEncoder`（`@timestamp/level/logger/thread/message/trace_id/exception`） | `TraceFilter` 写 MDC `trace_id` 并在结束时清理 |
| Java：`flink` | log4j2 `JsonTemplateLayout` | Kafka headers → proto → MDC `trace_id` |

## 3. 启动与验证

### 3.1 Docker Compose

```bash
docker compose -f deploy/docker-compose.yml --profile obs up -d loki alloy grafana
curl -fsS http://127.0.0.1:23037/ready
```

### 3.2 K8s

```bash
kubectl apply -k deploy/k8s/40-stateful
kubectl -n ns-infra rollout status daemonset/alloy
kubectl -n ns-infra logs ds/alloy --tail=50
```

## 4. 日志标签与常用 LogQL

Alloy 仅将低基数元数据作为 Loki 标签（`project`、`service`、`namespace`、`pod`、`container`、`app`、`node`、`stream`）；**严禁**将 `trace_id`、`user_id`、`delivery_id` 等高基数字段设为标签，查询时使用 `| json` 现场解析。

```logql
# 1) 按 trace_id 跨服务检索
{project="hq-push-gate"} |= "trace_id" | json | trace_id="<TRACE_ID>"

# 2) 某服务最近 15 分钟 ERROR 日志
{service="notify"} | json | level="ERROR"

# 3) K8s 按 namespace/app 过滤
{namespace="ns-push", app="ws-gateway"} |= "error"

# 4) 统计各服务错误行数
sum by (service) (count_over_time({project="hq-push-gate"} | json | level="ERROR" [5m]))
```

## 5. 保留期与排障

- 默认保留期：`retention_period: 336h`（14 天），`reject_old_samples_max_age: 168h`，`ingestion_rate_mb: 8`（突发 `16MB`）。
- **Loki 未就绪**：检查 `/loki` 卷权限（K8s 使用 `fsGroup: 10001`）。
- **Alloy 无日志**：Compose 检查 `/var/run/docker.sock` 只读挂载；K8s 检查 DaemonSet RBAC。
- **生产建议**：切换对象存储后端与多副本网关；Grafana 数据源地址保持不变。

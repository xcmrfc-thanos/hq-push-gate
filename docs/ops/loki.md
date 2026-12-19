# 日志采集与检索（Loki + Grafana Alloy）

> 适用：U0/U1 Docker Compose 与 K8s 预发/生产观测栈（P0-4）。日志平面职责固定为
> **Loki 存储/检索 + Grafana 统一入口**，指标仍由 Prometheus 承载，链路追踪由 Tempo 承载。
> 详细技术选型见 `docs/08-工程实施与仓库规范.md` §7.1。

## 1. 组件与端口

| 组件 | 镜像 | Compose 端口 | K8s 位置 | 说明 |
|---|---|---|---|---|
| Loki | `grafana/loki:3.4.2` | `23037 -> 3100` | `ns-infra/statefulset/loki` | 单节点文件存储，保留期默认 **14 天（336h）** |
| Alloy | `grafana/alloy:v1.7.5` | `23038 -> 12345`（UI） | `ns-infra/daemonset/alloy` | 采集容器/Pod stdout+stderr，推送 Loki |
| Grafana 数据源 | 已 provision | `23008 -> 3000` | `observability-grafana.yaml` | 自动加载 `Loki` 数据源（uid `hq-loki`） |

配置文件：

- `observability/loki/loki.yml`：Loki 配置（Compose 挂载；K8s ConfigMap 内容保持同步）。
- `observability/alloy/config.alloy`：Compose 通过 Docker API 采集所有容器日志。
- `observability/alloy/config-k8s.alloy`：K8s DaemonSet 通过 Kubernetes API 采集所有 Pod 日志。
- `observability/grafana/provisioning/datasources/loki.yml`：Grafana Loki 数据源。
- `deploy/k8s/40-stateful/observability-loki.yaml`、`observability-alloy.yaml`：K8s 清单。

## 2. 启动与验证

### 2.1 Docker Compose

```bash
# 需要 Docker socket 只读挂载；与 Prometheus/Grafana/Alertmanager 同属 obs profile
docker compose -f deploy/docker-compose.yml --profile obs up -d loki alloy grafana
# 验证 Loki 就绪
curl -fsS http://127.0.0.1:23037/ready
# Alloy UI（可选）
open http://127.0.0.1:23038
```

日志会在 30 秒内出现在 Grafana → Explore → 选择 `Loki` 数据源。Compose 的 Alloy 会采集
项目内全部容器（含 PostgreSQL/Redis/Kafka/ClickHouse/APISIX/业务容器），并为 `loki`/`alloy`
自身日志做排除，避免反馈循环。

### 2.2 K8s

```bash
kubectl apply -k deploy/k8s/40-stateful
kubectl -n ns-infra rollout status statefulset/loki
kubectl -n ns-infra rollout status daemonset/alloy
kubectl -n ns-infra logs ds/alloy --tail=50
```

- Alloy 以 DaemonSet 运行在所有节点（`tolerations: Exists`），只需要 `pods`/`namespaces`
  `get/list/watch` 与 `pods/log get` 权限，见 `observability-alloy.yaml` RBAC。
- Loki 使用 20Gi `standard` PVC 与 `emptyDir` 不适用（生产请按保留期/日志量评估扩容）。
- `prometheus.io/scrape` 注解已打在 Loki Pod 上（端口 3100），Prometheus 可按该注解采集 Loki 自身指标。

## 3. 日志标签与字段

Alloy 写入 Loki 的标签（低基数，适合做筛选）：

| 标签 | Compose 来源 | K8s 来源 |
|---|---|---|
| `project` | `com.docker.compose.project` | — |
| `service` | `com.docker.compose.service` | — |
| `namespace` | — | Pod namespace |
| `pod` | — | Pod 名 |
| `container` | 容器名（去 `/`） | 容器名 |
| `app` | — | `app` 标签 |
| `node` | — | 节点名 |
| `stream` | stdout/stderr | — |

业务结构化字段（`trace_id`、`event_id`、`delivery_id`、`service`、`level`、`err` 等）
保留在日志行 JSON 中，**不作为 Loki 标签**（避免 `trace_id` 等高基数标签撑爆索引）。
查询时用 LogQL 的 `| json` 现场解析。

> Go 服务使用 `slog.NewJSONHandler` 输出 JSON；Flink 使用 log4j2 `JsonTemplateLayout` 输出 JSON；
> Java/Python 仍有部分文本日志，管道不过滤原始行，文本日志同样可检索。

## 4. 常用 LogQL

```logql
# 1) 按 trace_id 跨服务检索（HTTP/Kafka 全链路 trace_id）
{project="hq-push-gate"} |= "trace_id" | json | trace_id="<TRACE_ID>"

# 2) 某服务最近 15 分钟 ERROR 日志
{service="notify"} | json | level="ERROR"

# 3) 死信增长相关日志
{project="hq-push-gate"} | json | msg=~".*dead.*|.*死信.*"

# 4) K8s 按 namespace/app 过滤
{namespace="ns-push", app="ws-gateway"} |= "error"

# 5) 统计各服务错误行数
sum by (service) (count_over_time({project="hq-push-gate"} | json | level="ERROR" [5m]))
```

## 5. 保留期与容量

| 项 | 值 | 配置位置 |
|---|---|---|
| 默认保留期 | 14 天（336h） | `observability/loki/loki.yml` / K8s ConfigMap `limits_config.retention_period` 与 `compactor.retention_enabled` |
| 拒绝过旧样本 | `reject_old_samples_max_age: 168h` | 同上 |
| 写入速率 | `ingestion_rate_mb: 8`，突发 16MB | 如需上调按集群日志量评估 |
| Compactor 清理 | 每 10 分钟，删除延迟 2h | `compactor.*` |

修改保留期时需同步改 Compose 配置与 K8s ConfigMap，并重启 Loki/重载 Pod。生产建议改用
S3/GCS 对象存储后端（`storage_config.object_store`）与多副本网关，Grafana 数据源地址不变。

## 6. 排障

- **Loki 未就绪**：`docker compose --profile obs logs loki` / `kubectl -n ns-infra logs statefulset/loki`，
  检查 `/loki` 卷写权限（K8s 使用 `fsGroup: 10001`）。
- **Alloy 无日志**：Compose 确认 `/var/run/docker.sock` 挂载权限；K8s 确认 ServiceAccount/RBAC
  与 `kubectl -n ns-infra logs ds/alloy` 中是否有 API 403/连接错误。
- **Grafana 找不到 Loki 数据源**：确认 `observability/grafana/provisioning/datasources/loki.yml`
  已挂载到 `/etc/grafana/provisioning/datasources/`（Compose 挂载整个 provisioning 目录）。
- **日志量过大**：调低采集范围（在 Alloy 配置中按 `service`/`namespace` 增加 `action = "drop"` 规则），
  或缩短 `retention_period`；不要将高基数字段（如 `trace_id`、`user_id`）设为 Loki 标签。

## 7. 已知边界

- 备份/对象存储归档与多副本 Loki 属生产基础设施增量项，本方案只交付单节点可用配置与保留策略。
- 容器日志采集依赖 Docker/Kubernetes 运行时日志；被节点轮转覆盖前的宿主机日志不在 Loki 中。
- Compose `--profile lite`（轻量模式）不启用 Loki/Alloy，见 `deploy/docker-compose.lite.yml`。

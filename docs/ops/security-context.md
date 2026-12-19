# 工作负载安全上下文、资源边界与成本标签

本文档记录 `docs/13` §四「镜像与供应链 / 成本治理」中工作负载加固部分的落地口径（`deploy/k8s/20-workloads/`、`deploy/k8s/00-platform/`、`deploy/k8s/overlays/`、`scripts/security/check-k8s-hardening.py`）。

## 1. Pod / 容器 securityContext

`deploy/k8s/20-workloads/*.yaml` 中全部 9 个 Deployment 统一配置：

```yaml
# Pod 级
securityContext:
  runAsNonRoot: true
  runAsUser: 10001
  runAsGroup: 10001
  fsGroup: 10001
  seccompProfile:
    type: RuntimeDefault
# 容器级
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
```

| 工作负载 | 命名空间 | 镜像运行用户 | readOnlyRootFilesystem | 可写临时目录 |
|---|---|---|---|---|
| hq-gateway / quote-push | ns-realtime | 10001（go.Dockerfile `app`） | 是 | `/tmp` emptyDir |
| ws-gateway / notify | ns-push | 10001 | 是 | `/tmp` emptyDir |
| biz-service | ns-query | 10001（biz.Dockerfile `USER 10001`） | 是（Spring/Tomcat 临时目录走 `/tmp`） | `/tmp` emptyDir |
| ai-query | ns-ai | 10001（ai.Dockerfile `USER 10001`） | 是（`PYTHONDONTWRITEBYTECODE=1` 避免写 `__pycache__`） | `/tmp` emptyDir |
| ingest-worker / outbox-publisher | ns-offline | 10001 | 是 | `/tmp` emptyDir |
| web | ns-web | 10001（web.Dockerfile `USER 10001`） | 是 | `/data` `/config` `/tmp` emptyDir |

同时为全部 Deployment 增加回滚友好设置：`revisionHistoryLimit: 5`、`progressDeadlineSeconds: 300`、`minReadySeconds: 5`、`imagePullPolicy: IfNotPresent`。

> 范围说明：`deploy/k8s/30-jobs/kline-reconcile.yaml`（CronJob）不在本包文件作用域内，尚未加 securityContext；已作为跨 worker 待办转交 @infra（见 §5）。

## 2. 一致标签与成本标签（app / environment / team）

- **基础工作负载标签**（`20-workloads/*.yaml` 的 metadata 与 Pod template）：
  `app`、`app.kubernetes.io/name`、`app.kubernetes.io/component`、`app.kubernetes.io/part-of: hq-push-gate`、`app.kubernetes.io/managed-by: kustomize`、`team: platform`。
- **命名空间标签**（`00-platform/ns-quota.yaml`）：`team: platform`、`app.kubernetes.io/part-of: hq-push-gate`，以及 `hq-tier: app|infra`。
- **环境/成本标签**（`overlays/{dev-desktop,staging,prod}/kustomization.yaml`）：
  使用 kustomize `labels`（`includeSelectors: false` + `includeTemplates: true`，避免改动不可变 Deployment selector）注入：
  `hq-env: dev-desktop|staging|prod`、`environment: dev|staging|prod`、`team: platform`、`app.kubernetes.io/part-of: hq-push-gate`。
- 成本归集口径：按 `environment` 区分环境、按 `team` 归属团队、按 `app` 归属服务；`hq-env` 保留兼容既有查询。

## 3. 资源边界：ResourceQuota + LimitRange

- `00-platform/ns-quota.yaml`：保留既有 `ns-realtime / ns-push / ns-query / ns-offline / ns-web` ResourceQuota，新增 `ns-ai` ResourceQuota（requests 4C/4Gi，limits 8C/8Gi）；`ns-infra` 由 Operator 管理有状态组件，不设配额。
- `00-platform/limitranges.yaml`（已接入 `00-platform/kustomization.yaml`）：为 6 个业务命名空间设置 `LimitRange` 默认 requests/limits 与单容器上限；`ns-infra` 不设默认 LimitRange，避免覆盖 Kafka/CK/PG/Redis/Flink Operator 的资源模型。
- 所有 20-workloads 容器均已显式声明 `resources.requests/limits`（cpu + memory），由 `scripts/security/check-k8s-hardening.py` 校验。

## 4. 静态校验与 CI 接线

```bash
python3 scripts/security/check-k8s-hardening.py
kubectl kustomize deploy/k8s/00-platform >/dev/null
kubectl kustomize deploy/k8s/20-workloads >/dev/null
kubectl kustomize deploy/k8s/overlays/dev-desktop >/dev/null
```

`check-k8s-hardening.py` 检查：标签完整性、Pod/容器 securityContext、requests/limits、Deployment 回滚字段、00-platform 的 Namespace/ResourceQuota/LimitRange、overlay 的 `environment`/`team` 成本标签。GitHub CI 的 `manifests` 任务执行上述检查与 kustomize 渲染校验。

## 5. 成本预算告警配置说明（转 @obs）

> 以下为交给 @obs 落地的配置口径；`observability/prometheus/rules.yml` 与 Alertmanager 路由不在本包文件作用域内，本包不直接修改。

**前提指标**：

- `kube-state-metrics` 暴露的 `kube_resourcequota{namespace, resourcequota, resource, type="used|hard"}`（用于命名空间配额水位）；
- 云账单导出或 Kubecost/OpenCost 的成本指标（如 `node_total_hourly_cost` / `container_cpu_allocation` / 账单 `billing_export`），按 `team`、`environment`、`app` 标签聚合；
- 指标需带上工作负载/命名空间的成本标签（见 §2），若 kube-state-metrics 未保留自定义标签，可在 Prometheus 侧通过 `namespace` 关联 `kube_namespace_labels{team,environment}` 补齐。

**建议告警规则（示例，阈值按预算调整）**：

```yaml
groups:
  - name: hq-cost-budget
    rules:
      - alert: HqNamespaceQuotaHigh
        expr: |
          sum by (namespace, resourcequota, resource) (
            kube_resourcequota{type="used", resource=~"requests.cpu|requests.memory|limits.cpu|limits.memory"}
          )
          /
          sum by (namespace, resourcequota, resource) (
            kube_resourcequota{type="hard", resource=~"requests.cpu|requests.memory|limits.cpu|limits.memory"}
          ) > 0.8
        for: 15m
        labels:
          severity: warning
          team: platform
        annotations:
          summary: "命名空间 {{ $labels.namespace }} 配额使用率 > 80%"
          description: "resource={{ $labels.resource }} 使用率 {{ $value | humanizePercentage }}，请评估扩容或成本预算。"
      - alert: HqEnvironmentBudgetExceeded
        # 需接入云账单/Kubecost 成本指标后启用；按 environment + team 聚合月度/日度成本
        expr: |
          sum by (environment, team) (hq_cost_budget_usage_ratio) > 1
        for: 1h
        labels:
          severity: warning
          team: platform
        annotations:
          summary: "环境 {{ $labels.environment }} / 团队 {{ $labels.team }} 超出成本预算"
          description: "请核对预算配置与资源配额，必要时降副本或下线非必要环境。"
      - alert: HqCostBudgetForecastExceeded
        # 可选：基于 predict_linear 的 7 天成本外推
        expr: |
          sum by (environment, team) (
            predict_linear(hq_cost_month_to_date[6h], 7 * 24 * 3600)
          ) > on(environment, team) group_left() hq_cost_budget_limit
        for: 1h
        labels:
          severity: warning
          team: platform
        annotations:
          summary: "环境 {{ $labels.environment }} / 团队 {{ $labels.team }} 预计 7 天内超预算"
```

**@obs 落地清单**：

1. 将 `HqNamespaceQuotaHigh` 合入 `observability/prometheus/rules.yml`（依赖 kube-state-metrics 已抓取；若未部署 kube-state-metrics 需补充）。
2. 接入云账单导出/Kubecost 后，按实际指标名替换 `hq_cost_budget_usage_ratio` / `hq_cost_month_to_date` / `hq_cost_budget_limit` 占位指标，并在 Alertmanager 路由到平台值班通道。
3. 在 Grafana 增加「成本与配额」面板：按 `environment` / `team` / `app` 展示配额使用率与成本趋势。
4. 预算阈值与审批：建议 staging 月预算低于 prod 的 20%，超预算 80% 预警、100% 告警并触发降副本/下线非必要环境流程（与 `docs/ops/oncall.md` / `stop-loss.md` 对齐）。

## 6. 跨 worker 待办

- `deploy/k8s/30-jobs/kline-reconcile.yaml` CronJob 的 securityContext / 资源/标签加固由 @infra 负责（本包不越界修改）；建议复用本文 §1 口径（CronJob 容器同样需要 `runAsNonRoot`、`allowPrivilegeEscalation: false`、`drop: ALL`、`seccompProfile: RuntimeDefault`，若脚本需写临时文件则挂 `/tmp` emptyDir 或 `readOnlyRootFilesystem: false` 并说明原因）。
- `deploy/k8s/40-stateful/` 中 `kafka-exporter`、`otel-collector`、`tempo` 等基础设施 Deployment 的 securityContext/资源加固由 @infra/@obs 在各自作用域补齐（本包 20-workloads 的 9 个业务 Deployment 已全部完成；prod overlay 渲染校验仅对业务工作负载断言）。

## 7. runtime 部署侧注入（20-workloads）

按 `docs/ops/apisix-gateway.md` §7 与 `docs/ops/observability-and-ai-quota.md`，本包已在 `20-workloads` 注入：

- **ai-query**：`HQ_TRUSTED_PROXIES` base 默认仅回环 `127.0.0.1,::1`（安全默认）；`staging`/`prod` overlay 通过 `patch-ai-trusted-proxies.yaml` 注入 `10.20.0.0/16,127.0.0.1,::1`（**占位值，上线前必须按实际 APISIX/集群 Pod CIDR 调整，禁止 `0.0.0.0/0`**）、`OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.ns-infra.svc:4317`、`OTEL_EXPORTER_OTLP_PROTOCOL=grpc`、`OTEL_SERVICE_NAME=ai-query`。
- **6 个 Go 服务**（hq-gateway / quote-push / ws-gateway / notify / ingest-worker / outbox-publisher）：同样注入 `OTEL_EXPORTER_OTLP_ENDPOINT` / `OTEL_EXPORTER_OTLP_PROTOCOL` / `OTEL_SERVICE_NAME`（未注入时仅保持 trace_id/traceparent 日志与头透传）。
- **ws-gateway**：`WS_GATEWAY_MAX_CONNS=200000`、`WS_GATEWAY_PING_INTERVAL=30s`、`WS_GATEWAY_READ_TIMEOUT=90s`、`WS_GATEWAY_DRAIN_GRACE=10s`；`terminationGracePeriodSeconds=60` 已满足 `>= DRAIN_GRACE+5s`，HPA 连接阈值 20000 低于 `MAX_CONNS`。
- 节点级 `nofile`/sysctl（`nofile >= 524288` 对应 20 万连接）由集群节点 bootstrap/containerd 配置负责，见 `docs/ops/ws-gateway-capacity.md` §2。
- **Compose 侧（@obs scope，未修改 `deploy/docker-compose.yml`）**：需为 Go/ai-query 服务补 `OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4317`、`OTEL_EXPORTER_OTLP_PROTOCOL=grpc`、`OTEL_SERVICE_NAME` 与 ai-query `HQ_TRUSTED_PROXIES`（单机 compose 默认回环 + 网关容器网段）。

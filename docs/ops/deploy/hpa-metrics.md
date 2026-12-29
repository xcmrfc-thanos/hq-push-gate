# HPA 指标与 prometheus-adapter 配置

本文档说明 `deploy/k8s/20-workloads/` 中 HPA 的指标来源、`prometheus-adapter` 前置与验证方法。

## 1. 当前 HPA 清单

| HPA | 命名空间 | 指标 | 依赖 |
|---|---|---|---|
| `ws-gateway` | ns-push | `Pods` 自定义指标 `ws_gateway_connections`（AverageValue 20000）+ `Resource` CPU 70% | 自定义指标需 prometheus-adapter + Prometheus；CPU 指标需 metrics-server |
| `hq-gateway` | ns-realtime | `Resource` CPU 70%（含内置 `/api/v1/rum`） | metrics-server |
| `market-worker` | ns-realtime | `Resource` CPU 70%（`MARKET_WORKER_COMPUTE_MODE=go|flink`） | metrics-server |
| `biz-service` | ns-query | `Resource` CPU 70%（容器内存上限 `1536Mi`，`-XX:MaxRAMPercentage=65.0`） | metrics-server |
| `ai-query` | ns-ai | `Resource` CPU 70%（`minReplicas: 2` / `maxReplicas: 8`，内存上限 `512Mi`） | metrics-server |

## 2. 指标名映射（关键）

`services/ws-gateway/cmd/ws-gateway/main.go` 实际暴露的 Prometheus gauge 名是 **`ws_connections`**（带 namespace/pod 等标签），而 `ns-push.yaml` 的 HPA 引用的是 **`ws_gateway_connections`**。两者通过 prometheus-adapter 的 custom rule 映射：

- 已在仓库提供参考 values：`deploy/k8s/00-platform/prometheus-adapter-values.yaml`
  - `seriesQuery: 'ws_connections{namespace!="",pod!=""}'`
  - `name.as: ws_gateway_connections`
  - `metricsQuery: avg_over_time(<<.Series>>{<<.LabelMatchers>>}[1m])`
  - `resources.overrides` 将 `namespace`/`pod` 映射到 Kubernetes 资源，使 HPA 能以 `Pods` 类型查询。

> 若后续把 ws-gateway 指标重命名或新增 `ws_gateway_connections` 原生指标，请同步更新该映射与 `ns-push.yaml` 注释。

## 3. 安装与配置

```bash
# 1) 资源指标（CPU/内存）依赖 metrics-server（多数托管集群已内置）
kubectl get apiservice v1beta1.metrics.k8s.io

# 2) prometheus-adapter（示例：Prometheus 在 monitoring 命名空间，服务名 prometheus-server）
helm repo add prometheus-community https://prometheus-community.github.io/helm-charts
helm repo update
helm upgrade --install prometheus-adapter prometheus-community/prometheus-adapter \
  -n monitoring --create-namespace \
  -f deploy/k8s/00-platform/prometheus-adapter-values.yaml \
  --set prometheus.url=http://prometheus-server.monitoring.svc \
  --set prometheus.port=80

# 3) 验证自定义指标 API 与 HPA 状态
kubectl get --raw "/apis/custom.metrics.k8s.io/v1beta1/namespaces/ns-push/pods/*/ws_gateway_connections" | jq .
kubectl -n ns-push get hpa ws-gateway
kubectl -n ns-push describe hpa ws-gateway
```

`kubectl get hpa` 的 `TARGETS` 应显示类似 `ws_gateway_connections/20k, cpu/70%`；若显示 `<unknown>/20k`，检查：

1. Prometheus 是否已抓取 ws-gateway `/metrics`（`deploy/observability/prometheus.yml` 抓取 job 与 Service 标签）；
2. prometheus-adapter 是否加载了 `custom` rules（`kubectl -n monitoring logs deploy/prometheus-adapter`）；
3. 指标标签中 `namespace`、`pod` 是否存在（`ws_connections{namespace="ns-push",pod=~"ws-gateway-.*"}`）。

## 4. 未部署 prometheus-adapter 时的行为

- `dev-desktop` overlay 已知限制：仅部署 metrics-server 时 CPU HPA 正常；`Pods` 自定义指标会报 `FailedGetResourceMetric`/`InvalidMetricSourceType`，HPA 不会按连接数扩缩，但 Deployment 正常运行，CPU 指标仍可驱动扩缩（取决于 HPA 对失败指标的处理）。
- 生产集群必须部署 prometheus-adapter 后再依赖按连接数扩容；部署前可按 `docs/ops/runbooks/load-test.md` 验证连接数→副本扩容曲线。
- 若暂时无法部署 adapter，可临时将 `ns-push.yaml` HPA 的 `Pods` 指标移除、仅保留 CPU 指标（需变更评审，不建议作为生产终态）。

## 5. 本地校验

```bash
python3 - <<'PY'
import yaml
docs=[d for d in yaml.safe_load_all(open('deploy/k8s/20-workloads/ns-push.yaml')) if d]
hpa=[d for d in docs if d.get('kind')=='HorizontalPodAutoscaler'][0]
print(hpa['spec']['metrics'])
PY
kubectl kustomize deploy/k8s/20-workloads >/dev/null && echo OK
```

# 混沌工程与故障演练（Chaos Mesh）

本文档说明 `deploy/k8s/chaos/` 的 Chaos Mesh 清单、安装前置、实验步骤、观测口径与清理方式，对应 `docs/architecture/04-capacity-and-perf.md` §3/§4（S3b 重连风暴、S6 故障演练）与 安全与生产基线「压测与混沌」缺口收口。README 中关于 Chaos Mesh 的 集群验收 集群执行口径现由本目录清单支撑（本包不修改 README）。

## 1. 清单

| 文件 | CRD / 动作 | 目标 | 持续时间 | 预期与恢复验证 |
|---|---|---|---|---|
| `pod-kill.yaml` | `PodChaos` / `pod-kill` | `ns-push` 中 `app=ws-gateway` 随机 1 Pod | 30s | 客户端断连后按退避重连，其他副本接管槽位；PDB `minAvailable: 2` + HPA 4→16 保证容量；观察 `ws_connections`、`ws_gateway_connections`、`ws_stale_messages_total` 与重连恢复时间（目标 MTTR < 5min，基线实测 9s） |
| `network-latency.yaml` | `NetworkChaos` / `delay` | `ns-realtime` 中 `app=hq-gateway` 全部 Pod | 60s | 注入 200ms±50ms 延迟；验证 hq-gateway 不退出、Kafka 瞬断指数退避自愈、下游消费 lag 告警触发，延迟结束后追平 |
| `network-partition.yaml` | `NetworkChaos` / `partition` | `ns-realtime/market-worker` ↔ `ns-push/ws-gateway` 双向 | 60s | `market-worker` 实时主链路不阻塞；`ws-gateway` 保留窗口内可补拉；恢复后无级联雪崩；观察 `ws_push` 积压与告警丢失数（目标 0） |

`kustomization.yaml` 聚合以上 3 个实验，`kubectl apply -k deploy/k8s/chaos/` 会同时创建，默认 30~60s 后自动结束。

## 2. 前置条件

1. 集群已安装 Chaos Mesh（CRD `chaos-mesh.org/v1alpha1`），建议固定版本：

```bash
helm repo add chaos-mesh https://charts.chaos-mesh.org
helm repo update
helm install chaos-mesh chaos-mesh/chaos-mesh \
  -n chaos-mesh --create-namespace --version 2.7.3 \
  --set chaosDaemon.runtime=containerd \
  --set chaosDaemon.socketPath=/run/containerd/containerd.sock
kubectl -n chaos-mesh get pods
kubectl get crd | grep chaos-mesh
```

> 若集群运行时为 Docker/CRI-O，请按实际 runtime 调整 `chaosDaemon.runtime` / `socketPath`。

2. 已部署 `deploy/k8s/overlays/{staging,dev-desktop}` 的业务工作负载与 Prometheus/Grafana 采集（`deploy/observability/prometheus.yml` 已抓取各服务 `/metrics`）。
3. 仅在 **staging / dev-desktop / 专用演练集群** 执行；生产环境必须走变更审批、低峰窗口、提前通知值班并确认回滚路径。

## 3. 执行步骤

```bash
# 0) 渲染校验（不依赖集群）
kubectl kustomize deploy/k8s/chaos >/dev/null

# 1) 记录演练前基线（commit、副本数、关键指标）
git rev-parse HEAD
kubectl -n ns-push get deploy ws-gateway
kubectl -n ns-realtime get deploy hq-gateway market-worker

# 2) 单独执行某一实验（推荐先单实验验证）
kubectl apply -f deploy/k8s/chaos/pod-kill.yaml
kubectl -n ns-push get podchaos ws-gateway-pod-kill -o yaml
kubectl -n ns-push get pods -l app=ws-gateway -w

# 网络延迟 / 分区
kubectl apply -f deploy/k8s/chaos/network-latency.yaml
kubectl -n ns-realtime get networkchaos hq-gateway-network-latency -o yaml
kubectl apply -f deploy/k8s/chaos/network-partition.yaml
kubectl -n ns-realtime get networkchaos market-worker-ws-gateway-partition -o yaml

# 3) 或一次执行全部实验（短时 30~60s 自动结束）
kubectl apply -k deploy/k8s/chaos/

# 4) 观测（Prometheus/Grafana）
#    - ws-gateway: ws_connections / ws_quote_frames_total / ws_stale_messages_total / 重连时间线
#    - Kafka lag 告警（hq-kafka 告警组）与 Flink checkpoint/restart
#    - 服务 /healthz /readyz 与 Pod 重启次数

# 5) 清理并确认恢复
kubectl delete -k deploy/k8s/chaos/
kubectl -n chaos-mesh get pods
kubectl -n ns-push rollout status deploy/ws-gateway --timeout=180s
kubectl -n ns-realtime rollout status deploy/hq-gateway deploy/market-worker --timeout=180s
```

## 4. 观测与验收

- **S3b（重连风暴）**：Pod kill 后客户端在保留窗口内 100% 可补拉、无级联雪崩；记录 MTTR（故障注入到恢复 ready 的时间）。
- **S6（故障矩阵）**：每项重复 ≥5 次取均值；告警丢失数目标 0；ingest 死信计数记录；客户端恢复时间线归档。
- **告警**：确认 `ServiceDown`、`hq-kafka` lag、Flink checkpoint/restart 告警在实验窗口内触发并按 `docs/ops/runbooks/oncall.md` 路由。
- 结果写入 `docs/ops/runbooks/load-test.md` 的「结果归档模板」（大体积日志/截图不入库，提交摘要与环境快照）。

## 5. 排障

- CRD 不存在：`kubectl get crd podchaos.chaos-mesh.org`，未安装先按 §2 安装 Chaos Mesh。
- 实验 Pending/NotReady：检查 `kubectl -n chaos-mesh logs ds/chaos-daemon` 与 runtime socket 配置。
- 网络实验无效：确认 CNI/内核支持 `tc`/`iptables`（Chaos Mesh 依赖 chaos-daemon 特权 DaemonSet）；云托管集群需确认节点权限。
- 实验未自动结束：`kubectl delete -k deploy/k8s/chaos/` 手动清理，并检查 `chaos-controller-manager` 日志。

# K8s 生产拓扑（`deploy/k8s/`）

> 返回 [运维文档索引](../../docs/ops/README.md) ｜ [仓库 README](../../README.md)

参考 [docs/architecture/06-slo-and-baseline.md](../../docs/architecture/06-slo-and-baseline.md) 与发布回滚手册 [docs/ops/runbooks/release-rollback.md](../../docs/ops/runbooks/release-rollback.md)。

## 目录与安装顺序

1. `kubectl apply -k deploy/k8s/00-platform/` —— 命名空间、ResourceQuota（`ns-push` `20C/36C`、`ns-query` `8C/10C`）、LimitRange、NetworkPolicy（含 `hq-tier: edge` 入口放行）、PriorityClass（`realtime` 最高）
2. 前置 Operator（外部安装，见下表）
3. `kubectl apply -k deploy/k8s/40-stateful/`（含 `configMapGenerator`，渲染请使用 `kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/40-stateful`）—— CloudNativePG PG 18（`shared_buffers=2GB` / `max_connections=300`）、`RedisReplication` + `RedisSentinel`（`maxmemory 3gb`）、Strimzi Kafka 4.4.0 KRaft、Altinity ClickHouse 26.8（PVC `500Gi` Retain + 内存上限）、FlinkDeployment（`parallelism: 2` / RocksDB / `runAsUser: 9999`）、PgBouncer（`pg-hq-pooler`，`max_db_connections=100`）、Grafana、`kafka-exporter:v1.12.0`、Alloy（`NODE_NAME` 过滤本节点 Pod）、node-exporter、blackbox
4. `kubectl apply -k deploy/k8s/10-config/ && kubectl apply -k deploy/k8s/20-workloads/ && kubectl apply -k deploy/k8s/30-jobs/`（`30-jobs` 含 `scripts-lib`、`sync-announcements` 与 `compute-daily-scores`，需 `--load-restrictor=LoadRestrictionsNone`；`backup.sh`/`restore.sh` 已内置于 `db-backup` 镜像）
5. 本地/开发单节点观测后端（可选）：`kubectl apply -k deploy/k8s/40-obs-local/`（仅 `overlays/dev-desktop` 引用；`prod` 对接外部 HA 后端）
6. 边缘网关：`kubectl apply -k deploy/k8s/50-edge/`（APISIX HA `replicaCount: 3`、`ApisixGlobalRule/global-prometheus`、`ApisixPluginConfig` 限流去重、17 条同步路由含统一 `/api/v1/scores/*`（ai-query）与 `/api/v1/rum`（hq-gateway）、cert-manager 与 status-page）

## 前置 Operator

| 组件 | Operator | 安装 |
|---|---|---|
| Kafka | Strimzi | `kubectl create -f https://strimzi.io/install/latest?namespace=ns-infra` |
| ClickHouse | Altinity | `kubectl apply -f https://github.com/Altinity/clickhouse-operator/raw/main/deploy/operator/install.yaml` |
| Flink | Flink Kubernetes Operator | `helm install flink-kubernetes-operator` |
| Redis | Redis Operator（OT-Container-Kit） | `helm install redis-operator`（部署 `RedisReplication` + `RedisSentinel`） |
| PostgreSQL 18 | CloudNativePG（或托管 RDS PG 18） | `kubectl apply --server-side -f https://raw.githubusercontent.com/cloudnative-pg/cloudnative-pg/release-1.26/releases/cnpg-1.26.0.yaml` |

## 渲染校验命令

一键校验（含安全加固检查 + 全部 overlays 与 chaos）：

```bash
make k8s-check
```

等价分步命令：

```bash
kubectl kustomize deploy/k8s/00-platform >/dev/null
kubectl kustomize deploy/k8s/10-config >/dev/null
kubectl kustomize deploy/k8s/20-workloads >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/30-jobs >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/40-stateful >/dev/null
kubectl kustomize deploy/k8s/40-obs-local >/dev/null
kubectl kustomize deploy/k8s/50-edge >/dev/null
kubectl kustomize deploy/k8s/overlays/dev-desktop >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/staging >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/prod >/dev/null
kubectl kustomize deploy/k8s/chaos >/dev/null
```

## 与开发态（Docker Compose）的差异

- 镜像使用不可变 tag `ghcr.io/<owner>/<service>:v1.0.0-<short-sha>`；Go 基础镜像为 `alpine:3.23`。
- Kafka 地址：`hq-kafka-bootstrap.ns-infra:9092`（Strimzi）；RF=3、`min.insync.replicas=2`。
- Redis 地址：`redis-hq-master.ns-infra.svc:6379`（`RedisReplication` + `RedisSentinel`）。
- CK：Altinity 2 shard × 2 replica，集群内 DNS 访问；宿主机 `23001+` 端口规划仅限本地 Compose。
- `ws-gateway` 缩容：`SIGTERM` → 应用内排空（`WS_GATEWAY_DRAIN_GRACE`）→ `preStop` 兜底，`terminationGracePeriodSeconds: 60`。

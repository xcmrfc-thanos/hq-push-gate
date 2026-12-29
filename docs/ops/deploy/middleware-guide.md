# 中间件部署、调优与排障指南（Middleware Guide）

> 覆盖本仓库实际使用的全部中间件与观测组件：PostgreSQL 18、ClickHouse 26.8、Redis 8.2、Kafka 4.4 KRaft、Apache Flink 2.3.1、APISIX 3.21.0、OTel/Tempo/Loki/Alloy/Grafana，以及**为何不引入 Elasticsearch、为何不内置双 OLAP 集群**。
> 从零启动流程见 [quickstart-tutorial.md](quickstart-tutorial.md)。

## 1. 总览与资源基线

| 组件 | 生产形态（`deploy/k8s/`） | 版本基线 | 关键清单 | 默认单实例 Requests / Limits |
|---|---|---|---|---|
| PostgreSQL | CloudNativePG（1 主 2 从）+ PgBouncer | `18` | `40-stateful/operators-cr.yaml`、`pgbouncer.yaml` | PG `1C/2Gi` ~ `4C/8Gi`；Pooler `50m/64Mi` ~ `500m/256Mi` |
| ClickHouse | Altinity（2 shard × 2 replica）+ Keeper | `26.8` | `40-stateful/operators-cr.yaml` | `2C/8Gi` ~ `4C/16Gi`（PVC `500Gi` Retain） |
| Redis | OT-Container-Kit `RedisReplication` + `RedisSentinel` | `8.2-alpine` | `40-stateful/operators-cr.yaml` | Redis `250m/1Gi` ~ `2C/4Gi`；Sentinel `100m/128Mi` ~ `500m/256Mi` |
| Kafka | Strimzi KRaft combined（3 副本）+ `kafka-exporter` | `4.4.0` / `v1.12.0` | `40-stateful/operators-cr.yaml`、`kafka-exporter.yaml` | Broker `1C/4Gi` ~ `4C/8Gi`（JBOD `500Gi`） |
| Apache Flink | 可选外置计算（`MARKET_WORKER_COMPUTE_MODE=flink`）：Flink Operator（`tick-rule-job` / `kline-job`）；`dev-desktop` 与 Compose 默认用 `market-worker` 内置 `go` 引擎 | `2.3.1` (`v2_3`) | `40-stateful/operators-cr.yaml` | JM/TM 各 `1C/2048m` |
| APISIX | Ingress Controller + HA Deployment（3 副本） | `3.21.0` | `50-edge/apisix-*.yaml`、`routes/*.yaml` | `500m/512Mi` ~ `2C/2Gi` |
| 可观测栈 | OTel Collector、Tempo、Loki、Alloy DaemonSet、Grafana | 见 Compose | `40-stateful/observability-*.yaml`、`40-obs-local/` | 端点统一收口于 `10-config/infra.yaml` |

## 2. PostgreSQL 18 + CloudNativePG + PgBouncer + `pg_trgm`

- **高可用与存储**：`Cluster/pg-hq`（`ns-infra`）部署 `3` 实例（1 主 2 从，服务 `pg-hq-rw` / `pg-hq-ro`），PVC `100Gi`，持续归档 WAL 到 `s3://hq-pg-backup/cnpg`（`retentionPolicy: 14d`）。
- **核心参数**（`40-stateful/operators-cr.yaml`）：
  - `max_connections: "300"`、`shared_buffers: "2GB"`、`effective_cache_size: "6GB"`、`work_mem: "16MB"`。
  - Lite 模式（`docker-compose.lite.yml`）：`max_connections=60`、`shared_buffers=64MB`、`work_mem=2MB`（容器 `mem_limit: 192m`）。
- **PgBouncer 连接池**（`40-stateful/pgbouncer.yaml`，已纳入 `40-stateful/kustomization.yaml`）：
  - `Pooler/pg-hq-pooler`（`2` 实例、`type: rw`、`poolMode: transaction`）。
  - 参数：`max_client_conn: "1000"`、`default_pool_size: "50"`、`reserve_pool_size: "10"`、`reserve_pool_timeout: "5"`、`max_db_connections: "100"`、`server_idle_timeout: "60"`、`server_lifetime: "3600"`。
  - **流量分工**：在线服务（`10-config/infra.yaml` 的 `HQ_PG_HOST`、`NOTIFY_PG_DSN`、以及 `MARKET_WORKER_COMPUTE_MODE=go` 时的 `MARKET_WORKER_PG_DSN`）统一走 **`pg-hq-pooler.ns-infra.svc:5432`**；**迁移（`migrate-job.yaml` / `apply.sh`）与备份（`backup.yaml`）强制直连 `pg-hq-rw.ns-infra.svc:5432`**。
  - 注意：`transaction` pooling 不支持会话级 `SET`/`LISTEN/NOTIFY`/会话级 advisory lock；`apply.sh` 默认使用事务级 `pg_advisory_xact_lock`，但发版迁移仍应保持直连主库。
- **模糊检索扩展 `pg_trgm`**：`migrations/postgres/0001_init.sql` 启用 `pg_trgm`，为 `symbol_meta`（`name` / `industry` / `concepts`）与 `"user"`（`username`）建立 GIN 索引，支撑低延迟中文模糊匹配。
- **排障**：`kubectl cnpg status pg-hq -n ns-infra` 检查复制延迟与 WAL 归档；连接打满时查看 `pg_stat_activity` 与 PgBouncer `SHOW POOLS`。

## 3. ClickHouse 26.8 + Keeper + PVC + TTL / 跳数索引

- **拓扑与持久化**：Altinity `ClickHouseInstallation/hq` 部署 **2 shard × 2 replica**（`ck_cluster`），依赖 `clickhouse-keeper.ns-infra.svc.cluster.local:2181` 协同；`volumeClaimTemplates`（`data-volume`，`ReadWriteOnce`，`500Gi`，`reclaimPolicy: Retain`）保障数据持久不随 Pod 销毁；`topologySpreadConstraints` 按可用区打散。
- **内存上限**：
  - 生产（`operators-cr.yaml`）：`max_server_memory_usage_to_ram_ratio: 0.75`、`default/max_memory_usage: 4000000000`（4GB）、`default/max_memory_usage_for_all_queries: 10000000000`（10GB）。
  - Lite 模式（`deploy/clickhouse/lite-config.xml`）：占比 `0.6`、`background_pool_size: 2`、`max_concurrent_queries: 16`、`mark_cache_size: 67108864`（64MB）。
- **核心表分区、TTL 与 skip index**（`migrations/clickhouse/0001_init.sql`）：

| 表 | 引擎 | 分区键 | 跳数索引（minmax） | TTL |
|---|---|---|---|---|
| `tick_local` | `ReplacingMergeTree(ingest_version)` | `(market, toYYYYMM(...ts_ms))` | `idx_tick_ts_ms` (`GRANULARITY 4`) | `12 MONTH` |
| `kline_local` | `ReplacingMergeTree(ingest_version)` | `(market, period_min, toYYYYMM(...begin_ts))` | `idx_kline_begin_ts` (`GRANULARITY 4`) | `5 YEAR` |
| `stock_daily` | `ReplacingMergeTree(ingest_version)` | `(market, toYear(date))` | — | `10 YEAR DELETE` |
| `stock_snapshot_latest` | `ReplacingMergeTree(ingest_version)` | `market` | `idx_snap_ts_ms` (`GRANULARITY 4`) | `7 DAY DELETE` |
| `stock_daily_indicator` | `ReplacingMergeTree(ingest_version)` | `(market, toYYYYMM(date))` | — | `3 YEAR DELETE` |
| `stock_daily_score` | `ReplacingMergeTree(ingest_version)` | `(market, toYYYYMM(date))` | — | `3 YEAR DELETE` |
| `alert_event_detail` | `ReplacingMergeTree(ingest_version)` | `(market, toYYYYMM(trigger_at))` | — | `90 DAY DELETE` |

- **物化视图**：`mv_tick_to_snapshot_latest` 在 `tick_local` 写入时自动增量更新 `stock_snapshot_latest`。
- **排障**：检查 `system.merges` / `system.mutations` 是否积压、`system.parts` 检查小 part 过多；内存超限（code 241）优先检查是否缺少时间/分区过滤条件或扩大 `max_memory_usage`。

## 4. Redis 8.2 + Sentinel + 淘汰策略

- **高可用**：OT-Container-Kit `RedisReplication`（`clusterSize: 3`，1 主 2 从，PVC `20Gi`）+ `RedisSentinel`（`clusterSize: 3`），通过 Service `redis-hq-master.ns-infra.svc:6379` 稳定指向当前主节点（避免 Redis Cluster `MOVED` 与单节点客户端/APISIX 不兼容）。
- **内存与淘汰策略**（`ConfigMap/redis-hq-config`）：
  - 生产：`maxmemory 3gb`、`maxmemory-policy allkeys-lru`。
  - Lite：`--appendonly yes --maxmemory 48mb --maxmemory-policy allkeys-lru`。
- **核心 Key 职责与容量控制**：
  - `snap:{market}:{symbol}`（Hash）：全市场最新快照完整字段（`market-worker` 推送模块写入，`biz-service` / `ai-query` 读取）。
  - `aicond:v2:{hash}`（`CondCache`）：NL2Cond 解析结果缓存（TTL 30min，不含用户身份）。
  - `refresh:{uid}` / `auth:deleted:{uid}`：刷新令牌与注销墓碑吊销态（墓碑 TTL 2h）。
  - `llm:quota:{global|ip|user}:*` 与 APISIX `limit-count`：配额与分布式限流计数（APISIX 配置 `allow_degradation: true`）。
  - `gwidslots:{gatewayId}` / `conn:{userId}`：`ws-gateway` 路由槽位与租约映射。
- **排障**：关注 `redis_memory_used_bytes / redis_memory_max_bytes` 与 `evicted_keys` 速率；若 `evicted_keys` 飙升，优先扩容 `maxmemory` 或检查异常无 TTL 大 Key。

## 5. Kafka 4.4 KRaft + Strimzi + `kafka-exporter`

- **架构**：Strimzi `KafkaNodePool/combined`（`roles: [controller, broker]`，`replicas: 3`，JBOD `500Gi`），Kafka `4.4.0`（KRaft 模式，无 ZooKeeper），`min.insync.replicas: 2`、`offsets.topic.replication.factor: 3`、`auto.create.topics.enable: false`。
- **Go 写入低延迟配置**（`packages/kafkax/kafkax.go`）：`kafka.Writer` 设置 **`BatchTimeout: time.Millisecond`（1ms）**，兼顾批量吞吐与端到端低延迟推送。
- **7 个冻结 Topic**：

| Topic | 分区 | 副本 | 保留 / 策略 |
|---|---|---|---|
| `tick_raw` | `24` | `3` | `retention.ms=259200000` (3d) |
| `rule_bcast` | `1` | `3` | `cleanup.policy=compact` |
| `alert_event` | `12` | `3` | `retention.ms=259200000` (3d) |
| `snapshot_kline` | `12` | `3` | `retention.ms=259200000` (3d) |
| `ws_push` | `64` | `3` | `retention.ms=3600000` (1h) |
| `notify_retry` | `6` | `3` | `retention.ms=259200000` (3d) |
| `dead_letter` | `3` | `3` | `retention.ms=604800000` (7d) |

- **监控告警**：`kafka-exporter:v1.12.0`（`ns-infra:9308/metrics`）。`KafkaOfflinePartitions` 告警表达式使用 **`kafka_topic_partition_leader == -1`**（KRaft 模式下无旧 JMX `kafka_controller_kafkacontroller_*` 指标）。
- **排障**：消费积压检查 `kafka_consumergroup_lag` 与 `FlinkBackpressureHigh`；离线分区优先检查 3 个 Strimzi Pod 健康与 PVC 磁盘余量。

## 6. 实时计算引擎切换：`MARKET_WORKER_COMPUTE_MODE=go` → `flink`

4 个 Go 服务中的 `market-worker`（`:23022`，通过 `MARKET_WORKER_ENABLE_PUSH` / `ENABLE_INGEST` / `ENABLE_ALERT_ARCHIVE` 开关合并推送、入库与告警归档）内置轻量 Go 实时计算引擎，**Compose 与 `dev-desktop` 默认 `go`，`staging`/`prod` 默认 `flink`**。

### 6.1 零停机 3 步扩容至 Apache Flink 2.3.1

1. **部署 Flink 作业**：应用 `deploy/k8s/40-stateful/operators-cr.yaml` 中的 `FlinkDeployment`（`tick-rule-job` 与 `kline-job`），启动时自动从 PostgreSQL 加载全量活跃规则并进入 `RUNNING`。
2. **切换计算模式并滚动 `market-worker`**：将 `infra-endpoints` 中 `MARKET_WORKER_COMPUTE_MODE` 从 `go` 改为 `flink`，执行 `kubectl -n ns-realtime rollout restart deploy/market-worker`。
3. **重叠期幂等吸收**：短暂双跑窗口内，下游 `notify` 基于 `delivery_id` 去重、ClickHouse `ReplacingMergeTree(ingest_version)` 按版本去重，零告警丢失、零脏数据。

### 6.2 Flink 2.3.1 部署基线（`tick-rule-job` / `kline-job`）

- **部署与并发对齐**：两作业位于 `ns-realtime`，均配置 `taskmanager.numberOfTaskSlots: "2"` 与 **`job.parallelism: 2`**，确保槽位与并行度 1:1 匹配无闲置。
- **状态后端与序列化优化**：
  - `state.backend.type: rocksdb` + `state.backend.incremental: "true"`（增量 Checkpoint，30s 间隔，`EXACTLY_ONCE`，`RETAIN_ON_CANCELLATION`）。
  - `RuleMatchFunction`：同标的脉冲规则共享单个 `ValueState<SpikeSlidingWindow>`（带 TTL），显著降低 RocksDB 状态读写放大。
  - `KlineWindowFunction`：累计基线合并为纯 POJO `ValueState<KlineBaselineState>`，走 Flink `PojoSerializer` 零 Kryo 回退。
- **安全加固**：Pod `securityContext` 强制 `runAsNonRoot: true`、`runAsUser/Group/fsGroup: 9999`、`seccompProfile: RuntimeDefault`，容器 `allowPrivilegeEscalation: false`、`capabilities.drop: [ALL]`。
- **HA 与 Savepoint 恢复**：`high-availability.type: kubernetes`（ConfigMap/Lease RBAC `Role/flink-ha`），HA 元数据落 `s3://hq-flink-ha/<job>/ha`，Checkpoint/Savepoint 落 `s3://hq-flink-ckpt/<job>/{checkpoints,savepoints}`，`upgradeMode: savepoint`。指标 reporter 端口 `:9250`。
- **排障**：Checkpoint 超时重点检查 `FlinkBackpressureHigh` 与 S3 写入延迟；升级回滚见 [release-rollback.md](../runbooks/release-rollback.md)。

## 7. APISIX 3.21.0 边缘网关

- **高可用与性能**（`50-edge/apisix-helm-values.yaml`）：`replicaCount: 3`、`PodDisruptionBudget`（`minAvailable: 2`）、`nginx.workerConnections: 65536`、`serviceMonitor.enabled: true`。
- **全局 Prometheus 指标**（`50-edge/apisix-global-rules.yaml`）：`ApisixGlobalRule/global-prometheus`（与 Compose `global_rules` 对齐）统一启用 `prometheus` 插件（`prefer_name: true`）。
- **插件复用与限流去重**：`50-edge/routes/auth-rest.yaml` 定义 `ApisixPluginConfig`（`limit-20` / `limit-120`，基于 `redis-hq-master.ns-infra.svc:6379` + `allow_degradation: true`），避免在每条路由重复内联配置。
- **WS 连接保护**：`/ws` 路由启用 `limit-conn`（`conn: 100`、`burst: 20`、`default_conn_delay: 0.1`）与 `limit-req`（`rate: 5`、`burst: 2`），且 upstream `read/send=3600s`。
- **路由同步门禁**：Compose 与 K8s 保持 **17 条同步路由**（统一 `/api/v1/scores/*` 路由至 `ai-query`、`/api/v1/rum` 路由至 `hq-gateway`，共 8 个 upstream，禁用被动健康检查误判 `429`），由 `python3 scripts/security/check-apisix-sync.py` 强制校验。详情见 [apisix-gateway.md](../security/apisix-gateway.md)。

## 8. 可观测栈（OTel / Tempo / Loki / Alloy / Grafana）

- **集中端点收口**：所有服务与采集器的 OTLP / Loki / Tempo 地址统一在 `deploy/k8s/10-config/infra.yaml` 配置（`overlays/prod` 可整体覆写为托管后端）。
- **OTel Collector 协议分工**：
  - Go 全系与 Java `biz-service`（`-javaagent:/app/opentelemetry-javaagent.jar -XX:MaxRAMPercentage=65.0`）：**`:4317`（`grpc`）**。
  - Python `ai-query`（轻量零重依赖导出器）：**`:4318`（`http/json`）**。
  - 本地 Compose 宿主机端口：`23034 -> 4317`、`23035 -> 4318`。
- **Tempo / Loki**：本地单节点清单位于 `40-obs-local/`（仅 `overlays/dev-desktop` 引用）；生产 `overlays/prod` 排除该目录并接入外部 HA 后端。Loki 默认保留期 `336h`（14 天）。
- **Alloy DaemonSet**（`40-stateful/observability-alloy.yaml`）：使用 `NODE_NAME`（`spec.nodeName` Downward API）在 `discovery.kubernetes` 中过滤**仅采集本节点 Pod**，避免跨节点重复拉取日志；推送目标经 `LOKI_PUSH_URL` 从 `infra-endpoints` 注入。
- **Grafana**：`grafana:13.4.0`，仪表盘通过 `configMapGenerator` 自动加载，管理员密码强制经 `grafana-admin` Secret 注入。

## 9. 为何不引入 Elasticsearch 与第二套 OLAP 集群

| 候选组件 | 结论 | 架构依据 |
|---|---|---|
| **Elasticsearch** | **不引入** | A 股全市场约 **5,300** 只标的，合并基本面、日频指标、4 维客观评分与实时快照后，`ai-query` 的内存 `MarketSnapshotStore` 仅占 **约 3 MB**，支持无锁原子切换（毫秒级全市场筛选）；模糊检索由 PostgreSQL 18 `pg_trgm` GIN 索引覆盖，日志检索由 Loki 承载。引入 ES 会平白增加数 GB JVM 内存、双写一致性与分片运维成本。 |
| **第二套 OLAP（如外置分析库）** | **不内置** | 默认链路的行情、K 线、日频指标、4 维评分与 90 天 `alert_event_detail` 归档已全部由 ClickHouse `26.8`（`migrations/clickhouse/0001_init.sql`）统一承担，避免维护双 OLAP 集群。未来若有重度 BI/联邦分析需求，可按外置联邦查询方式通过 Catalog 挂载 ClickHouse/PostgreSQL，无需迁移存量数据。 |

# IaC、对象存储/凭据、Flink HA 与 PgBouncer

## 1. Terraform IaC（VPC / DNS / RDS / S3）

骨架位于 `deploy/terraform/`，详见 `deploy/terraform/README.md`：
- 模块：`modules/vpc`（VPC/公私子网/IGW/NAT/路由表）、`modules/dns`（Route53 zone + 记录）、
  `modules/rds`（PostgreSQL 18 RDS：Multi-AZ、存储加密、14 天自动备份、Secrets Manager 托管 master 口令、`max_connections=300`）、
  `modules/s3`（4 个桶：`hq-pg-backup` / `hq-db-backup` / `hq-flink-ckpt` / `hq-flink-ha`，版本化 + SSE + 生命周期 + 桶策略拒绝非 TLS + 可选 IRSA Role）；
- 环境示例：`envs/prod/terraform.tfvars.example`、`envs/staging/terraform.tfvars.example`（仅占位，不含真实密钥/域名/邮箱）；
- 校验状态：本机未安装 terraform/tofu，未执行 `terraform fmt/validate`；已人工检查 HCL 结构。接入真实账号前执行：
  ```bash
  cd deploy/terraform
  terraform fmt -check -recursive
  terraform init -backend=false && terraform validate
  ```
- 外部依赖（仅云环境可完成）：真实 AWS 账号与 state backend（S3+DynamoDB）、EKS/节点组与 VPC 接线、RDS PostgreSQL 18 引擎/参数族在目标区域可用性验证、Route53 域名注册商 NS 切换、`terraform plan/apply` 实测。

## 2. 对象存储桶策略与凭据

| 桶 | 用途 | K8s 引用 |
|---|---|---|
| `hq-pg-backup` | CloudNativePG barmanObjectStore 基线 + WAL 归档（PITR） | `40-stateful/operators-cr.yaml` `spec.backup.barmanObjectStore.destinationPath=s3://hq-pg-backup/cnpg` |
| `hq-db-backup` | 逻辑备份 CronJob（pg_dump → S3，保留 14d） | `30-jobs/backup.yaml` `S3_BUCKET=hq-db-backup` |
| `hq-flink-ckpt` | Flink checkpoint / savepoint | FlinkDeployment `state.checkpoints.dir` / `state.savepoints.dir` |
| `hq-flink-ha` | Flink Kubernetes HA metadata `storageDir` | FlinkDeployment `high-availability.storageDir` |

桶策略（`modules/s3`）：
- 默认拒绝非 TLS（`aws:SecureTransport=false`），Public Access Block 全开，`BucketOwnerEnforced`，SSE-S3（或传入 KMS key 用 `aws:kms`）；
- 版本化开启；生命周期按 `backup_retention_days` 过期对象并清理非当前版本/未完成分片；
- 可选 `s3_allowed_principals` 生成最小权限 Allow 语句；默认不写任何 IAM 用户密钥。

凭据（二选一，推荐 IRSA；不提交真实 AK/SK）：
1. **IRSA（推荐）**：`enable_s3_iam_roles = true` + `oidc_provider_arn`/`oidc_provider_url`，Terraform 生成每桶 Role（信任 K8s SA subjects：`ns-infra/backup`、`ns-infra/default`、`ns-realtime/flink`）。K8s 侧为对应 ServiceAccount 加 `eks.amazonaws.com/role-arn` 注解，并可移除 Secret 环境变量/`s3Credentials` 静态引用；
2. **静态密钥占位**：由部署流水线/External Secrets 写入 Secret：
   - `ns-infra/backup-s3-credentials`（`access-key-id`、`secret-access-key`、`region`）：供 CNPG `barmanObjectStore.s3Credentials` 与 `backup-logical` CronJob 的 aws CLI 共用；
   - `ns-realtime/flink-s3-credentials`（同名键）：FlinkDeployment `podTemplate` 注入 `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`/`AWS_REGION`。
   当前清单默认引用 Secret（骨架文件为空值）；仓库不保存真实密钥。
- S3 兼容存储（MinIO/OSS）：可在 `backup.yaml` 设置 `S3_ENDPOINT_URL`，CNPG 增加 `endpointURL`，Flink 增加 `s3.endpoint`/`s3.path.style.access`（见 §3）；需自行确保桶/凭据对应。

## 3. Flink HA 存储与 checkpoint 配置

`deploy/k8s/40-stateful/operators-cr.yaml` 已补充：
- **HA**：`high-availability.type: kubernetes`（ConfigMap leader 选举）+ `high-availability.storageDir: s3://hq-flink-ha/<job>/ha`；
  并新增 `ServiceAccount/flink`、`Role/flink-ha`、`RoleBinding/flink-ha`（namespace `ns-realtime`：ConfigMap/Pod/Service/Lease 读写）；
- **Checkpoint/Savepoint**：`state.checkpoint-storage: filesystem`、`state.checkpoints.dir` 与 `state.savepoints.dir` 分目录、`execution.checkpointing.mode: EXACTLY_ONCE`、30s 间隔、min-pause 10s、timeout 10min、max-concurrent 1、`RETAIN_ON_CANCELLATION`、`state.backend.type: rocksdb` + `state.backend.incremental: true`；
- **凭据注入**：`podTemplate` 挂 `flink-main-container` 环境变量，从 `flink-s3-credentials` Secret 注入（不写进 flinkConfiguration 明文）；
- `upgradeMode: savepoint` 保留，与 savepoints 目录配套。

接线前置（需集群实测）：
1. 作业镜像 `ghcr.io/hqpush/flink-jobs:1.0.0` 需包含 Flink S3 插件（`flink-s3-fs-hadoop` jar 在 `plugins/s3-fs-hadoop` 或 lib）与 RocksDB 状态后端；Flink 官方镜像自带，需确认自定义镜像拷贝；
2. Flink Kubernetes Operator 需支持 `high-availability.type: kubernetes` 并允许 operator 管理 SA/ConfigMap（operator 已装）；RBAC Role 给 JobManager pod 足够权限；
3. S3 桶 `hq-flink-ckpt` / `hq-flink-ha` 存在且凭据可读写；对象存储（AWS S3 默认 endpoint，自建 S3 需额外配置 endpoint/path-style）；
4. 验证：提交/更新 FlinkDeployment 后 `kubectl -n ns-realtime get flinkdeployments` 状态 RUNNING，JobManager 日志出现 checkpoint completed，S3 出现 `checkpoints/`、`savepoints/`、`ha/` 对象；主备 JM 切换（删 JM pod）后作业从 HA 恢复。

## 4. PgBouncer 连接池（CNPG Pooler，已启用）

- 清单：`deploy/k8s/40-stateful/pgbouncer.yaml`（`Pooler/pg-hq-pooler`，`2` 实例，`type: rw`，`poolMode: transaction`，`default_pool_size: 50`、`reserve_pool_size: 10`、`max_db_connections: 100`、`max_client_conn: 1000`）。
- 已纳入 `deploy/k8s/40-stateful/kustomization.yaml`；部署前需确认集群已安装 CNPG Operator（含 Pooler CRD，如 `cnpg-1.26.0`）。
- 连接预算：`notify`（含内置 Outbox relay）20 + `market-worker`（仅 `COMPUTE_MODE=go` 时需连接 PG）5 + `ai-query` 5 + `biz-service` Hikari 10 ≈ 40；PgBouncer 单实例 `max_db_connections=100`，PG `max_connections=300`（已在 `40-stateful/operators-cr.yaml` 设置），保留余量给迁移/备份/运维连接。
- 路由分工：`deploy/k8s/10-config/infra.yaml` 中在线服务（`HQ_PG_HOST`、`NOTIFY_PG_DSN`、以及 `MARKET_WORKER_PG_DSN`）已统一指向 **`pg-hq-pooler.ns-infra.svc:5432`**；迁移（`30-jobs/migrate-job.yaml`）与备份（`30-jobs/backup.yaml`）保持直连 **`pg-hq-rw.ns-infra.svc:5432`**。
- 注意：
  - `transaction` pooling 不支持会话级状态（session `SET`、`LISTEN/NOTIFY`、会话级 advisory lock 等）；代码中如依赖需改 `poolMode: session` 或保留直连 `pg-hq-rw`；
  - 迁移 `apply.sh` 默认使用 `pg_advisory_xact_lock`（事务级，兼容 transaction pooling），但发版 Job 仍保持直连 `pg-hq-rw`；
  - 已有 `10-config` 中 `NOTIFY_PG_DSN` 等含 `sslmode=require`，需确认 PgBouncer TLS/内网明文配置与客户端 `sslmode` 匹配（CNPG Pooler 默认集群内明文，需按环境设置 `sslmode=disable` 或开启 TLS）。

## 5. 剩余外部依赖（仅集群/云可验证）
- Terraform 实际 `init/validate/plan/apply` 与云资源创建；
- EKS OIDC/IRSA 注册与 S3 实际读写（或静态密钥注入流水线）；
- RDS 18 可用性/参数族确认与 CNPG vs RDS 二选一落地；
- PgBouncer Pooler CRD apply 与 transaction pooling 兼容性/连接数压测；
- Flink S3 HA/checkpoint 实际切换与恢复演练。

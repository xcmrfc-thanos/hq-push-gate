# Terraform 基础设施骨架（AWS：VPC / Route53 / RDS PostgreSQL 18 / S3）

> 状态：骨架与可复用模块已提供；**尚未在真实云账号 `terraform init/plan/apply` 验证**（当前环境未安装 terraform，需在有 Terraform ≥1.6 + AWS 凭据的 CI/堡垒机执行）。仓库不包含任何云凭据、真实域名、真实邮箱或 state 文件。

## 目录

```
deploy/terraform/
├── versions.tf                 # required_version / aws provider / S3 backend 注释示例
├── variables.tf                # 全局变量（VPC/域名/RDS/S3/IRSA）
├── main.tf                     # 组合 modules：vpc / dns / rds / s3(for_each 4 buckets)
├── outputs.tf                  # 供 K8s Secret/ConfigMap 与运维使用的输出
├── modules/
│   ├── vpc/                    # VPC、public/private 子网、IGW、NAT、路由表
│   ├── dns/                    # Route53 hosted zone + records（CNAME/别名可按变量调整）
│   ├── rds/                    # PostgreSQL 18 RDS：Multi-AZ、加密、备份保留、Secrets Manager 托管口令
│   └── s3/                     # 桶、版本化、SSE、生命周期、BucketPolicy（拒绝非 TLS）、可选 IRSA Role
└── envs/
    ├── prod/terraform.tfvars.example
    └── staging/terraform.tfvars.example
```

## 使用步骤

```bash
# 1. 准备变量与远端 state（建议 S3 backend + DynamoDB 锁，见 versions.tf 注释）
cd deploy/terraform
cp envs/prod/terraform.tfvars.example envs/prod/terraform.tfvars
# 编辑 terraform.tfvars：真实域名、区域、实例规格、APISIX LB DNS、桶名等（禁止写入密钥）

# 2. 格式化与校验
terraform fmt -recursive
terraform init -backend-config=envs/prod/backend.hcl
terraform validate
terraform plan -var-file=envs/prod/terraform.tfvars -out=tfplan
terraform apply tfplan
```

> 首次接入真实账号前需确认：目标区域支持 PostgreSQL 18 的 RDS `engine_version` 与 `parameter_group_family`（变量可覆盖为区域实际支持版本）；EKS 集群（或托管 K8s）与节点组需落在本模块创建的私有子网，且安全组放行 APISIX/Service 到节点；ACM/cert-manager 签发由 `deploy/k8s/50-edge/cert-manager.yaml` 负责，DNS 记录由本模块 `domain_name` + `apisix_lb_dns_name` 生成。

## 关键输出与 K8s 接线

| Terraform 输出 | 用途 / 对应 K8s 资源 |
|---|---|
| `rds_endpoint` / `rds_address` / `rds_port` / `rds_db_name` | `deploy/k8s/10-config/infra.yaml` 的 `pg-hq-rw.ns-infra.svc` 可替换为 RDS endpoint（或保留 CNPG 自建集群，二者按部署形态二选一） |
| `rds_master_user_secret_arn` | AWS Secrets Manager 托管 master 口令（`manage_master_user_password = true`，不出现在 tfvars/state）；由流水线同步到 `backup-secrets.pg-password`、`migrate-secrets.pg-password`、`app-secrets.HQ_PG_PASSWORD` |
| `pg_backup_bucket_name` | CloudNativePG `Cluster.spec.backup.barmanObjectStore.destinationPath` 的桶（`s3://hq-pg-backup/cnpg`） |
| `db_backup_bucket_name` | 逻辑备份 CronJob `backup-logical` 的 `S3_BUCKET`（默认 `hq-db-backup`） |
| `flink_ckpt_bucket_name` / `flink_ha_bucket_name` | FlinkDeployment `state.checkpoints.dir` / `state.savepoints.dir` / `high-availability.storageDir` |
| `s3_buckets[*].iam_role_arn` | 开启 `enable_s3_iam_roles` 后用于 IRSA：给 K8s ServiceAccount 加注解 `eks.amazonaws.com/role-arn`，替代静态 AK/SK Secret（需配置 EKS OIDC provider） |
| `route53_name_servers` / `dns_record_fqdns` | 域名注册商 NS 配置与 cert-manager HTTP-01 前置 DNS 检查 |

## S3 桶策略与凭据（不提交任何密钥）

- **桶策略**（`modules/s3`）：
  - `DenyInsecureTransport`：拒绝所有非 TLS（`aws:SecureTransport=false`）访问；
  - `AllowConfiguredPrincipals`：仅在 `s3_allowed_principals` 非空时生成，按最小权限授予 List/Get/Put/Delete（服务端默认加密 SSE-S3 或 KMS，版本化开启，生命周期按 `backup_retention_days` 自动过期并清理旧版本/未完成分片）；
  - Public Access Block 全开、BucketOwnerEnforced、强制 HTTPS。
- **凭据来源（二选一，推荐 IRSA）**：
  1. **IRSA（推荐）**：`enable_s3_iam_roles = true` + OIDC 变量，生成各桶最小权限 Role；K8s 侧为相关 ServiceAccount（`ns-infra/backup`、`ns-realtime/flink`）配置 `eks.amazonaws.com/role-arn` 注解并去掉静态 Secret 依赖；当前清单（`30-jobs/backup.yaml`、`operators-cr.yaml`）默认使用 Secret 引用，切换 IRSA 时同步改 `env`/`s3Credentials`；
  2. **静态密钥（占位）**：由部署流水线把 IAM 最小权限 Access Key 写入 `ns-infra/backup-s3-credentials`、`ns-realtime/flink-s3-credentials`（`access-key-id`/`secret-access-key`/`region`），禁止入库/写进 tfvars。注意 CNPG `barmanObjectStore.s3Credentials` 需要 Secret 中的 AccessKey/SecretKey 键。
- **桶名唯一性**：S3 桶名全局唯一，示例默认名（`hq-pg-backup` 等）与 K8s 清单一致；若已被占用，请在 tfvars 使用带环境/账号后缀的名字并同步修改 `deploy/k8s/30-jobs/backup.yaml`、`40-stateful/operators-cr.yaml` 中的 `destinationPath`/`S3_BUCKET`。

## 本地静态校验现状
- 本环境未安装 `terraform`/`tofu`，因此未运行 `terraform fmt/validate`；已人工检查 HCL 结构（provider/模块输入输出一一对应、无硬编码凭据/邮箱/域名真实值、`for_each`/`dynamic` 语法）。在有 Terraform 的环境执行：
  ```bash
  terraform fmt -check -recursive && terraform init -backend=false && terraform validate
  ```
- 未创建任何云资源；RDS 引擎版本/实例类型/子网 CIDR 需按实际区域与集群规划调整。

对象存储、Flink HA 存储目录、PgBouncer 连接池的详细说明见 `docs/ops/terraform.md`。

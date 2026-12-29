# Terraform 基础设施骨架（AWS：VPC / Route53 / RDS PostgreSQL 18 / S3）

> 返回 [运维文档索引](../../docs/ops/README.md) ｜ [K8s 生产拓扑](../k8s/README.md) ｜ [仓库 README](../../README.md)
>
> 状态：骨架与可复用模块已提供；尚未在真实云账号执行 `terraform init/plan/apply`（需在具备 Terraform ≥1.6 与 AWS 凭据的受控环境运行）。仓库不包含任何云凭据、真实域名、真实邮箱或 state 文件。

## 目录

```text
deploy/terraform/
├── versions.tf                 # required_version / aws provider
├── backend.tf.example          # 远端 S3 backend + DynamoDB 锁模板
├── variables.tf                # 全局变量（含 multi_az_nat_gateway、VPC/域名/RDS/S3/IRSA）
├── main.tf                     # 组合 modules：vpc / dns / rds / s3（4 buckets）
├── outputs.tf                  # 供 K8s Secret/ConfigMap 与运维使用的输出
├── modules/
│   ├── vpc/                    # VPC、public/private 子网、IGW、单/多 AZ NAT（multi_az_nat_gateway）、路由表
│   ├── dns/                    # Route53 hosted zone + records
│   ├── rds/                    # PostgreSQL 18 RDS：Multi-AZ、加密、备份保留、Secrets Manager 托管口令
│   └── s3/                     # 桶、版本化、SSE、生命周期、BucketPolicy（拒绝非 TLS）、可选 IRSA Role
└── envs/
    ├── prod/terraform.tfvars.example     # multi_az_nat_gateway = true
    └── staging/terraform.tfvars.example  # multi_az_nat_gateway = false
```

## 使用步骤

```bash
cd deploy/terraform
cp backend.tf.example backend.tf
cp envs/prod/terraform.tfvars.example envs/prod/terraform.tfvars
# 编辑 backend.tf 与 terraform.tfvars：填入真实 bucket/域名/区域/规格/APISIX LB DNS（禁止写入密钥）

terraform fmt -check -recursive
terraform init
terraform validate
terraform plan -var-file=envs/prod/terraform.tfvars -out=tfplan
terraform apply tfplan
```

## 关键输出与 K8s 接线

| Terraform 输出 | 用途 / 对应 K8s 资源 |
|---|---|
| `rds_endpoint` / `rds_address` / `rds_port` / `rds_db_name` | 替代 `deploy/k8s/40-stateful/pgbouncer.yaml` 后端或 `30-jobs` 迁移/备份直连的 `pg-hq-rw.ns-infra.svc`（在线服务在 `10-config/infra.yaml` 统一经 `pg-hq-pooler.ns-infra.svc` 接入） |
| `rds_master_user_secret_arn` | AWS Secrets Manager 托管口令（`manage_master_user_password = true`），经外部同步注入 `backup-secrets` / `migrate-secrets` / `app-secrets` |
| `pg_backup_bucket_name` | CloudNativePG `barmanObjectStore.destinationPath`（`s3://hq-pg-backup/cnpg`） |
| `db_backup_bucket_name` | `backup-logical` CronJob 的 `S3_BUCKET`（默认 `hq-db-backup`） |
| `flink_ckpt_bucket_name` / `flink_ha_bucket_name` | FlinkDeployment `state.checkpoints.dir` / `state.savepoints.dir` / `high-availability.storageDir` |
| `s3_buckets[*].iam_role_arn` | 开启 `enable_s3_iam_roles` 后用于 EKS IRSA，替代静态 AK/SK Secret |
| `route53_name_servers` / `dns_record_fqdns` | 域名 NS 配置与 `cert-manager` 签发前置 DNS 检查 |

## 安全与高可用要点

- **多 AZ NAT**：通过 `multi_az_nat_gateway` 控制（prod 示例为 `true`，每 AZ 独立 NAT 与私有路由表；staging 示例为 `false`，单 NAT 降低成本）。
- **S3 桶策略**：拒绝非 TLS（`aws:SecureTransport=false`）、开启 Public Access Block 与 SSE、按 `backup_retention_days` 自动过期。
- **凭据策略**：优先 IRSA（`enable_s3_iam_roles = true`），否则仅通过流水线注入 `backup-s3-credentials`、`flink-s3-credentials`。
- **容器运行时对齐**：业务 Go 镜像统一基于 `alpine:3.23`（见 `deploy/docker/go.Dockerfile`）。

对象存储、Flink HA 存储目录与 PgBouncer 连接池说明见 [docs/ops/deploy/terraform.md](../../docs/ops/deploy/terraform.md)。

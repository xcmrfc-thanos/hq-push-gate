# 备份、PITR 与恢复演练

> 目标口径：ADR-027 RPO ≤ 5 分钟（WAL 持续归档 + PITR），RTO ≤ 30 分钟（恢复演练验证）。
> 覆盖对象：PostgreSQL 18（业务主库）、ClickHouse（行情明细归档）、Flink checkpoint/savepoint（对象存储）。
> 凭据一律来自环境变量 / K8s Secret，仓库不保存任何真实密钥。

## 1. 备份架构

| 层 | 方式 | 频率 | 产物/位置 | 说明 |
|---|---|---|---|---|
| PG 逻辑全量 | `scripts/backup/backup.sh --mode full`（`pg_dump -Fc`）→ S3 | 每日 02:00（`backup-logical` CronJob，Asia/Shanghai） | `s3://hq-db-backup/postgres/logical/<YYYYMMDD_HHMMSS>/` | 细粒度单库恢复；保留 14 天（`S3_RETENTION_DAYS` + 本地 `RETENTION_DAYS`） |
| PG 物理基线 + WAL/PITR | CloudNativePG `ScheduledBackup` + `backup.barmanObjectStore` | 每日 02:30 UTC + 持续 WAL 归档 | `s3://hq-pg-backup/cnpg` | RPO 分钟级；`retentionPolicy: 14d`；见 `deploy/k8s/30-jobs/backup.yaml` 与 `40-stateful/operators-cr.yaml` |
| PG 自建/非 CNPG | `scripts/backup/backup.sh --mode basebackup`（`pg_basebackup -Fp -Xs`） | 按需/定时 | 本地或 S3 | 需服务端已开启 WAL 归档（`archive_mode=on`/`archive_command`） |
| ClickHouse | `ALTER TABLE ... FREEZE WITH NAME bk_<stamp>` | 每日/按需 | CK 数据目录 `shadow/bk_<stamp>/` | 可选 `CK_SHADOW_DIR` 打包为 `ck_shadow_bk_<stamp>.tar.gz` 随 S3 上传；生产建议原生 `BACKUP TABLE ... TO Disk('s3_backup', ...)` 或 `clickhouse-backup` |
| Flink 状态 | 增量 checkpoint + savepoint | 30s / 发版前 | `s3://hq-flink-ckpt/...`（HA 元数据见 `docs/ops/deploy/terraform.md`） | 作业恢复与升级依赖，不替代 PG 备份 |

K8s 清单：
- `deploy/k8s/30-jobs/backup.yaml`
  - `ScheduledBackup/pg-hq-daily-backup`（CloudNativePG）
  - `CronJob/backup-logical`（逻辑全量上传 S3；`SKIP_CK=1`，CK 由集群侧独立方案处理）
  - Secret 骨架：`backup-secrets`（`pg-password`、`ck-password`、`alert-webhook-url`）、`backup-s3-credentials`（`access-key-id`、`secret-access-key`、`region`）
- 镜像 `ghcr.io/hqpush/db-backup:1.0.0` 构建自 `scripts/backup/Dockerfile`（上下文=仓库根）。

## 2. `scripts/backup/backup.sh` 用法

```bash
# 逻辑全量 + CK FREEZE + 上传对象存储（凭据仅环境变量）
PGPASSWORD=... S3_BUCKET=hq-db-backup S3_PREFIX=postgres/logical \
  scripts/backup/backup.sh --mode full

# 物理基线（PITR 用；需 pg_basebackup 权限与 WAL 归档）
PGPASSWORD=... scripts/backup/backup.sh --mode basebackup

# 只备份 PG / 只备份 CK / 不上传 / 预演
PGPASSWORD=... scripts/backup/backup.sh --skip-ck
scripts/backup/backup.sh --skip-pg --dry-run
scripts/backup/backup.sh --help
```

每次备份目录包含：
- `pg_<db>.dump`（或 `pg_basebackup/`、`ck_shadow_bk_<stamp>.tar.gz`、`clickhouse-freeze.txt`）
- `manifest.json`（时间戳/模式/文件列表/SHA-256/字节数）
- `SHA256SUMS`（`sha256sum -c` 兼容）
- `_SUCCESS`（最后写入，用于判断上传/备份包完整）

保留策略：
- 本地：`RETENTION_DAYS`（默认 14）清理 `$BACKUP_ROOT/20*_*` 旧目录；
- 对象存储：`S3_RETENTION_DAYS`（默认同 `RETENTION_DAYS`）按前缀时间戳清理；同时建议在 Terraform S3 模块配置 bucket lifecycle（`deploy/terraform/modules/s3` 已带规则）作为兜底；
- `--no-upload` 仅保留本地产物。

失败告警钩子：设置 `BACKUP_FAILURE_WEBHOOK` 或 `ALERT_WEBHOOK_URL` 后，脚本任一命令失败会 POST JSON
`{"source":"hq-backup","status":"failed","exit_code":...,"stamp":...}` 并返回非 0。K8s 中由 Secret `backup-secrets.alert-webhook-url` 注入。

## 3. 恢复脚本 `scripts/restore/restore.sh`

```bash
# 1) 校验备份包（_SUCCESS + SHA256SUMS）
scripts/restore/restore.sh verify ./backups/<stamp>

# 2) 逻辑全量恢复（可从本地目录/文件或 s3:// 前缀下载后先校验再恢复）
PGPASSWORD=... scripts/restore/restore.sh pg ./backups/<stamp>/pg_hqpush.dump --clean
PGPASSWORD=... scripts/restore/restore.sh pg s3://hq-db-backup/postgres/logical/<stamp>/pg_hqpush.dump --clean

# 3) ClickHouse FREEZE 恢复：查询 system.backup_log 并打印分区 ATTACH 步骤
scripts/restore/restore.sh ck bk_<stamp> --shadow-dir /var/lib/clickhouse/shadow

# 4) PITR：生成 CloudNativePG recovery Cluster 清单（输出到 stdout，人工审阅后 apply）
scripts/restore/restore.sh pitr --target-time 2026-12-19T02:00:00Z --name pg-hq-recovery
```

### PG 逻辑恢复注意事项
- `--clean --if-exists` 会 DROP 目标库中同名对象，执行前确认连接的是恢复目标（演练库/新库），生产覆盖前先摘流量并快照；
- `--single-transaction` 可选（失败整体回滚，但要求 `--clean` 下无并发连接阻塞）；
- 恢复后核对：`schema_migrations` 行数与 checksum（`scripts/migrate/apply.sh --verify`）、核心表行数、`pg_restore --list`。

### PITR 恢复流程（CloudNativePG）
1. 阻断写入：将业务 Deployment 缩容到 0 或切只读（`kubectl -n ns-realtime scale deploy --all --replicas=0` 等按 runbook）；
2. `scripts/restore/restore.sh pitr --target-time <UTC RFC3339> --name pg-hq-recovery` 生成清单，审阅 `destinationPath`/Secret 引用后 `kubectl apply -f -`；
3. 等待 `pg-hq-recovery` 就绪（CNPG 自动从对象存储拉基线并回放 WAL 至目标时间）；
4. 校验数据与 `schema_migrations`，将 `pg-hq-rw` Service 指向恢复集群（或改 `infra-endpoints` 中 `HQ_PG_HOST`/DSN 指向新集群）；
5. 切回业务、观察错误率与延迟；保留原集群只读供事后分析，确认无误后再清理。

> 注意：PITR 需要 `Cluster.backup.barmanObjectStore` 已配置且 WAL 持续归档成功（`kubectl cnpg status pg-hq` 查看 `Continuous Backup status`）。若仅逻辑备份可用，则退化为恢复到最近 `pg_dump` 点（RPO=24h），必须在复盘中记录。

### ClickHouse 恢复
- 将 `shadow/bk_<stamp>/<table>/<partition>` 硬链接/复制到 `<table>/detached/<partition_id>/` 后执行
  `ALTER TABLE <db>.<table> ATTACH PARTITION '<partition_id>'`；
- 或使用原生 `RESTORE TABLE ... FROM Disk('s3_backup', ...)`（需 CK 侧配置 S3 disk 与凭据）。

## 4. 恢复演练（每周 + 发版前）

演练检查表（记录到本文件"演练记录"或发布单）：
1. [ ] 确认最近 24h 内 `pg-hq` barmanObjectStore 归档无失败（`kubectl cnpg status pg-hq`；Prometheus 指标见 §5）；
2. [ ] 取最新 `backup-logical` 产物，`scripts/restore/restore.sh verify` 通过；
3. [ ] 在隔离库/临时集群执行 `restore.sh pg`，校验 `schema_migrations` checksum 与核心表行数；
4. [ ] 执行一次 PITR 到演练目标时间（可用临时 namespace），记录 **RTO**（从发起恢复到可读写耗时）；
5. [ ] 校验 CK `system.backup_log` 存在最近 FREEZE 记录，抽查分区 ATTACH 步骤；
6. [ ] 记录演练结果、失败点与改进项；失败即开高优（SEV-0）修复项。

建议演练目标：RPO ≤ 5min（PITR）、RTO ≤ 30min；每月至少一次完整 PITR 演练，每周验证备份包可恢复。

### 演练记录模板

```markdown
- 日期 / 执行人：
- 备份时间戳与对象存储路径：
- 恢复方式（logical / PITR / CK）与目标时间点：
- 校验结果（verify / schema_migrations / 行数）：
- RTO / RPO 实测：
- 异常与改进项：
```

## 5. 指标与告警要求（obs 协作项）

`deploy/observability/prometheus/rules/platform-and-capacity.yml` 已纳入以下告警规则：

```yaml
- alert: BackupJobFailed
  expr: kube_job_failed{namespace="ns-infra", job_name=~"backup-logical-.*"} > 0
  for: 0m
  labels: { severity: critical }
  annotations:
    summary: "数据库备份 Job 失败"
    description: "backup-logical CronJob 最近一次运行失败，需检查日志与对象存储凭据；RPO 风险。"

- alert: BackupCronJobStale
  # 超过 26h 未成功（正常每日 02:00，留 2h 余量）
  expr: time() - kube_cronjob_status_last_successful_time{namespace="ns-infra", cronjob="backup-logical"} > 26 * 3600
  for: 10m
  labels: { severity: warning }
  annotations:
    summary: "备份超过 26 小时未成功"
    description: "backup-logical 最近成功时间过期，检查 CronJob 调度/镜像拉取/集群资源。"

- alert: CnpgBackupFailed
  expr: increase(cnpg_collector_last_failed_backup_timestamp_seconds[24h]) > 0
  for: 0m
  labels: { severity: critical }
  annotations:
    summary: "CloudNativePG barmanObjectStore 备份/WAL 归档失败"
    description: "检查 kubectl cnpg status pg-hq 与对象存储可达性/凭据；PITR WAL 归档可能中断。"

- alert: CnpgBackupMissing
  expr: time() - max(cnpg_collector_last_available_backup_timestamp_seconds) > 26 * 3600
  for: 10m
  labels: { severity: warning }
  annotations:
    summary: "CloudNativePG 超过 26 小时无可用备份"
    description: "ScheduledBackup 未产出或对象存储不可达。"
```

> 指标名以 CloudNativePG 1.26 导出器为准（上架前用 `curl :9187/metrics | grep cnpg_collector` 核对）；K8s Job 指标依赖 kube-state-metrics（`kube_job_failed` / `kube_cronjob_status_last_successful_time`）。若未部署 kube-state-metrics，至少接入 `BACKUP_FAILURE_WEBHOOK` 到 Alertmanager/IM。

## 6. 未落地外部依赖（需集群/云环境）
- S3/RDS 桶与 IAM 凭据实际注入（`deploy/terraform` 仅骨架 + Secret 占位，不含真实密钥）；
- 生产集群 CNPG 备份与 PITR 实测（需真实对象存储与多节点集群）；
- ClickHouse 生产备份方案（原生 BACKUP Disk 或 clickhouse-backup 部署）与恢复演练；
- Alertmanager 生产 Webhook URL（随环境注入）。

# 数据库 Schema 迁移规范与执行（docs/13 二「Schema 迁移」）

## 1. 现状与加固项

`scripts/migrate/apply.sh`（v2）已修复/加固：

| 问题（docs/13） | 处理 |
|---|---|
| 按文件名字典序执行（`V10__` 排在 `V1__` 前） | `list_sql_files` 提取 `V{n}` 数值并 zero-pad 后排序（V1 < V2 < V10），重复版本号/非法命名直接失败 |
| 无锁 | PostgreSQL 每个迁移事务内 `pg_advisory_xact_lock(724501001)` + 事务内重查 `schema_migrations`，多执行器并发只会应用一次（`--no-transaction` 用会话级 `pg_advisory_lock`）；ClickHouse 用 `--status/--verify` 预检 + 单执行器（K8s Job），DDL 要求自身幂等 |
| 无事务 | PG 默认 `psql --single-transaction`：迁移 SQL 与 `schema_migrations` 登记同事务，任一失败一起回滚；`--no-transaction` 仅用于 `CONCURRENTLY` 等（失败可能部分生效，必须人工核对） |
| checksum/记录不一致 | 执行前预检：已应用迁移文件被修改（checksum mismatch）或 DB 有记录但仓库缺文件（drift）在 apply 前 fail-fast；旧记录 checksum 为空时自动回填；`--verify` 独立校验 |
| 未接入 CI 和 k8s Job | CI 静态校验 `scripts/migrate/verify_migrations.py`；K8s Job `deploy/k8s/30-jobs/migrate-job.yaml`（镜像 `scripts/migrate/Dockerfile`） |
| 无 online DDL 规范 | 见 §4 |

## 2. 用法

```bash
# 状态 / 校验 / 预演（只读）
PGPASSWORD=... scripts/migrate/apply.sh --status
PGPASSWORD=... scripts/migrate/apply.sh --verify
PGPASSWORD=... scripts/migrate/apply.sh --dry-run

# 应用全部 pending 迁移（PG 默认；--target ck 跑 ClickHouse；all 两者）
PGPASSWORD=... scripts/migrate/apply.sh --target pg
CH_URL=http://127.0.0.1:23004 scripts/migrate/apply.sh --target ck

# 基线登记（旧库已有表结构，仅登记 V1..VN 不执行）
PGPASSWORD=... scripts/migrate/apply.sh --base 11

# 不可进事务的在线 DDL（如 CREATE INDEX CONCURRENTLY）
PGPASSWORD=... scripts/migrate/apply.sh --no-transaction
```

环境变量：`PGHOST/HQ_PG_HOST`、`PGPORT/HQ_PG_PORT`、`PGUSER/HQ_PG_USER`、`PGPASSWORD/HQ_PG_PASSWORD`、`PGDATABASE/HQ_PG_DB`、`PSQL_BIN`；`CH_URL/CH_USER/CH_PASSWORD`。

退出码：0 成功；非 0 失败（检查日志：checksum mismatch / drift / SQL 错误）。`--status`、`--verify`、`--dry-run` 在检测到不一致时也返回非 0，便于 CI 阻断。

### 语义说明
- 每个 PG 迁移文件在独立事务中执行；迁移文件内**不要**再写 `BEGIN;`/`COMMIT;`（`verify_migrations.py` 会报错）；
- 迁移失败（含 checksum/漂移预检失败）不会登记 `schema_migrations`；已应用的迁移文件不可修改，修正需新增更高版本迁移；
- `--base N` 仅登记 checksum，不执行 SQL，用于存量库纳入版本管理；
- ClickHouse 无多语句事务：迁移文件应使用 `IF NOT EXISTS`/幂等 DDL；每条语句按 `;` 拆分经 HTTP 执行，全部成功后才登记 `schema_migrations_ck`，失败重跑需先修复已部分执行对象（建议先 `--dry-run`/在预发验证）；
- Doris 迁移（`migrations/doris/`）不参与 `apply.sh` 自动执行（Doris 表重建/动态分区切换由运维按 `docs/ops/compliance-privacy.md` 在维护窗口手工执行），但 `verify_migrations.py` 会在目录存在时校验其命名规范、版本唯一连续与可执行语句非空。

## 3. K8s 与 CI 接入

- 镜像：`docker build -f scripts/migrate/Dockerfile -t ghcr.io/hqpush/db-migrate:0.1.0 .`（含 `migrations/`）。
- K8s Job：`deploy/k8s/30-jobs/migrate-job.yaml`（ns-infra，`backoffLimit: 0`，Secret `migrate-secrets.pg-password` 注入）。
  发版顺序：`kubectl -n ns-infra delete job migrate-pg --ignore-not-found && kubectl apply -f deploy/k8s/30-jobs/migrate-job.yaml` → 等待 complete → 再滚动业务 Deployment；失败时禁止继续发版。
  Job 名称固定，重跑前需删除旧 Job（或流水线用 `kubectl create job --from=cronjob/...` 生成唯一名）。
- CI 静态门（已纳入 GitHub Actions）：`.github/workflows/ci.yml` 的 `migrations-and-version` 任务与 `.github/workflows/release.yml` 的 `verify-release` 任务均执行 `python3 scripts/migrate/verify_migrations.py`（校验 PG/CK/Doris 命名/唯一连续版本/MySQL 方言/事务控制/CONCURRENTLY/VERSION+CHANGELOG），`ci.yml` 同时执行 `bash -n scripts/migrate/apply.sh scripts/backup/backup.sh .githooks/pre-commit`；若 Docker 可用，额外跑 `apply.sh --dry-run`/临时 PG 容器冒烟。

## 4. Online DDL / 大表变更规范

PostgreSQL 常见锁风险与约定：
1. **优先可事务 DDL**：`ADD COLUMN`（无默认或常量默认 PG 11+ 快速）、建普通索引（小表/低峰）可在事务内；迁移文件保持短小，避免长事务阻塞写入；
2. **大表索引/约束**：使用 `CREATE INDEX CONCURRENTLY` / `ADD CONSTRAINT ... NOT VALID` + 后续 `VALIDATE CONSTRAINT` 分步；`CONCURRENTLY` 迁移文件必须单独一次 `--no-transaction` 执行，不能与事务性迁移同批，且需在本文"例外清单"登记（表名、预计时长、回滚语句）；
3. **删列/改类型**：先发兼容代码（expand-contract），删列/改类型放在后续版本并确认无代码引用；避免 `ALTER COLUMN TYPE` 重写大表锁表；
4. **backfill**：大表数据回填走分批脚本（非迁移事务），带主键游标与限速，避免长事务与 WAL 膨胀；
5. **回滚**：迁移脚本不写自动回滚；每个高风险迁移在 PR 中附手工回滚 SQL（通常为反向 DDL）并在预发演练；P0 事故按 `docs/ops/backup-restore.md` 用备份/PITR 恢复；
6. **ClickHouse**：`ALTER TABLE ... ADD COLUMN` 轻量；避免大范围 mutation，必要时新表 + `EXCHANGE TABLES`/视图切换。

### 例外清单（--no-transaction / 特殊迁移）
| 版本文件 | 原因 | 执行方式 | 预计影响 | 回滚 |
|---|---|---|---|---|
| （暂无） | — | — | — | — |

## 5. 验证与自检记录（本地 Docker PG 18 实测）
- 数值顺序：新增 V4/V5/V10 临时迁移，`--dry-run` 输出 V4→V5→V10（V1/V2 已应用）；
- 失败回滚：含语法错误的 V3 迁移执行返回非 0，探测表未创建、`schema_migrations` 无 V3 记录；
- checksum 篡改：修改已应用 V1 后 `--status`/apply 均报 `CHECKSUM MISMATCH` 并返回 1，apply 不继续执行后续迁移；
- drift：插入仓库不存在的 `V99__ghost.sql` 记录后 `--verify` 报 `DRIFT` 返回 1；
- 并发安全：事务内 advisory lock + 事务内重查；`--no-transaction` 会话级锁已用临时迁移验证可登记；
- ClickHouse 流程沿用原有 HTTP 单语句执行 + checksum 校验（未在本地起 CK 容器冒烟，需在预发验证）。

## 6. 说明 / 跨 worker 协作
- `scripts/migrate/verify_migrations.py` 会在 `migrations/postgres` 出现 `BEGIN/COMMIT` 或 `CONCURRENTLY` 时失败；`@bizsec` 新增迁移请遵循 §4（若确需 CONCURRENTLY，在本文件例外清单登记并改用 `--no-transaction` 执行，且与 infra 协调是否放宽静态检查）；
- `deploy/k8s/30-jobs/kustomization.yaml` 已包含 `migrate-job.yaml` 与 `backup.yaml`，并修正原 `../../scripts` 为 `../../../scripts`（kustomize 构建需 `--load-restrictor LoadRestrictionsNone`）。

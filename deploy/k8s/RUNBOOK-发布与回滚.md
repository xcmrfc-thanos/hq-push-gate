# 发布、迁移与回滚手册（RUNBOOK，收口 docs/13 P0-6）

## 1. 镜像不可变版本规范

- 版本号单一事实源为仓库根 `VERSION`（SemVer），变更明细记录在 `CHANGELOG.md`；
- 禁止在 `staging` / `prod` 使用 `0.1.0` 或 `latest` 覆盖式 tag；每次发布打 Git Tag `v<semver>` 触发 `.github/workflows/release.yml`，产出不可变镜像 tag `v<semver>-<short-sha>`；
- 通过 `kustomize edit set image` 更新 `deploy/k8s/overlays/{staging,prod}/kustomization.yaml` 后执行 `kubectl apply -k`。

## 2. 数据库迁移顺序（向前兼容原则）

1. **先扩后缩（Expand & Contract）**：所有 PostgreSQL（`migrations/postgres/V*.sql`）与 ClickHouse（`migrations/clickhouse/V*.sql`）增量迁移必须在应用上线前执行，仅允许向后兼容的新增列/新表，严禁在同一次发布中删除仍在读取的旧列，且禁止修改已应用迁移文件（`apply.sh` 强制校验 SHA-256）。
2. 执行前先备份：`PGPASSWORD=... bash scripts/backup/backup.sh`。
3. 预检状态与完整性：`PGPASSWORD=... bash scripts/migrate/apply.sh --target all --status`（或 `--dry-run`）。
4. 执行增量迁移：`PGPASSWORD=... bash scripts/migrate/apply.sh --target all`（按版本号数值升序幂等应用并登记 `schema_migrations` / `schema_migrations_ck` + SHA-256 checksum）。

## 3. 标准发布流程（Staging → Prod）

```bash
# 1. 预发演练
kubectl apply -k deploy/k8s/overlays/staging
kubectl -n ns-query rollout status deploy/biz-service --timeout=180s
kubectl -n ns-ai rollout status deploy/ai-query --timeout=180s
kubectl -n ns-push rollout status deploy/notify deploy/ws-gateway --timeout=180s

# 2. 预发冒烟：登录 → AI 选股 → 策略雷达试跑 → Hook Test Ping → WS 订阅

# 3. 生产发布（确保 Secret 已由 External Secrets / CI 注入，HQ_PROFILE=prod 门禁生效）
kubectl apply -k deploy/k8s/overlays/prod
kubectl -n ns-query rollout status deploy/biz-service --timeout=180s
```

## 4. 一键应急回滚

### 4.1 无状态服务回滚（Go / Java / Python / Web）

```bash
kubectl -n ns-query rollout undo deploy/biz-service
kubectl -n ns-ai rollout undo deploy/ai-query
kubectl -n ns-push rollout undo deploy/notify deploy/ws-gateway
kubectl -n ns-offline rollout undo deploy/ingest-worker deploy/outbox-publisher
kubectl -n ns-web rollout undo deploy/web
```

### 4.2 Flink 流作业回滚（基于 Savepoint）

1. 发布前触发 Savepoint：`flink stop -p s3://hq-flink/savepoints/<release-tag> <job-id>`
2. 回滚时用旧版 JAR 从 Savepoint 恢复：`flink run -s s3://hq-flink/savepoints/<release-tag> -d <prev-jar>`

### 4.3 死信与失败事件重放

- `outbox_event` 积压/死信预览与重放：`python3 scripts/ops/replay_dlq.py --mode outbox --limit 100 --dry-run`（确认后加 `--apply`）
- 策略雷达失败 Hook 排查：`python3 scripts/ops/replay_dlq.py --mode radar --limit 50`，或在 PC「Hooks 雷达 → 投递日志」点击单条「重放」。

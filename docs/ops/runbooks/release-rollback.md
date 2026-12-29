# 发布、迁移与回滚手册

## 1. 镜像不可变版本规范

- 版本号单一事实源为仓库根 [VERSION](../../../VERSION)（`1.0.0`），变更明细记录在 [CHANGELOG.md](../../../CHANGELOG.md)。
- 禁止在 `staging` / `prod` 使用 `latest` 或覆盖式旧版本标签；每次发布打 Git Tag `v<semver>` 触发 `.github/workflows/release.yml`，产出不可变镜像 tag `v<semver>-<short-sha>`（11 镜像矩阵：4 个 Go 服务 `hq-gateway` / `market-worker` / `notify` / `ws-gateway`、`ai-query`、`web`、`biz-service`、`flink-jobs`、`status-page`、`db-backup`、`db-migrate`）。
- 通过 `kustomize edit set image` 更新 `deploy/k8s/overlays/{staging,prod}/kustomization.yaml` 后执行 `kubectl apply -k`。
- 含 `configMapGenerator` 的目录（`30-jobs`、`40-stateful`、`overlays/staging`、`overlays/prod`）渲染或校验时必须带 `--load-restrictor=LoadRestrictionsNone`。

## 2. 数据库迁移顺序（先扩后缩）

1. 所有 PostgreSQL（`migrations/postgres/[0-9][0-9][0-9][0-9]_*.sql`，当前基线 `0001_init.sql`）与 ClickHouse（`migrations/clickhouse/0001_init.sql`）迁移必须在应用上线前执行，禁止修改已应用迁移文件（`apply.sh` 强制校验 SHA-256 与十进制连续版本号）。
2. 执行前先备份：`PGPASSWORD=... bash scripts/backup/backup.sh`。
3. 预检状态与完整性：`PGPASSWORD=... bash scripts/migrate/apply.sh --target all --status`（或 `--dry-run`）。
4. 执行迁移：`PGPASSWORD=... bash scripts/migrate/apply.sh --target all`（按版本号数值升序幂等应用并登记 checksum）。

## 3. 标准发布流程（Staging → Prod）

```bash
# 1. 渲染预检（含 configMapGenerator 需 --load-restrictor=LoadRestrictionsNone）
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/staging >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/prod >/dev/null

# 2. 预发发布
kubectl apply -k deploy/k8s/overlays/staging
kubectl -n ns-query rollout status deploy/biz-service --timeout=180s
kubectl -n ns-ai rollout status deploy/ai-query --timeout=180s
kubectl -n ns-push rollout status deploy/notify deploy/ws-gateway --timeout=180s
kubectl -n ns-realtime rollout status deploy/hq-gateway deploy/market-worker --timeout=180s
kubectl -n ns-web rollout status deploy/web deploy/status-page --timeout=180s

# 3. 预发冒烟：登录 → AI 选股 → 策略雷达试跑 → Hook Test Ping → WS 订阅（ws-ticket）
#    或运行 python3 scripts/ops/smoke_e2e.py

# 4. 生产发布（确保 Secret 已由 External Secrets / CI 注入，HQ_PROFILE=prod 门禁生效）
kubectl apply -k deploy/k8s/overlays/prod
kubectl -n ns-query rollout status deploy/biz-service --timeout=180s
```

## 4. 一键应急回滚

### 4.1 无状态服务回滚（Go / Java / Python / Web / Infra）

```bash
kubectl -n ns-query rollout undo deploy/biz-service
kubectl -n ns-ai rollout undo deploy/ai-query
kubectl -n ns-push rollout undo deploy/notify deploy/ws-gateway
kubectl -n ns-realtime rollout undo deploy/hq-gateway deploy/market-worker
kubectl -n ns-web rollout undo deploy/web deploy/status-page
```

### 4.2 实时计算模式切换：`MARKET_WORKER_COMPUTE_MODE=go` → `flink`（零停机 3 步）

> Compose 与 `dev-desktop` 默认 `MARKET_WORKER_COMPUTE_MODE=go`（`market-worker` 内置 Go 轻量计算引擎）；`staging` 与 `prod` 默认 `flink`。

1. **部署 Flink 作业**：部署 `FlinkDeployment`（`tick-rule-job` 与 `kline-job`，位于 `ns-realtime`），启动时自动从 PostgreSQL 加载全部活跃规则。
2. **切换模式并滚动 `market-worker`**：将 `infra-endpoints` 中的 `MARKET_WORKER_COMPUTE_MODE` 更新为 `flink`，执行 `kubectl -n ns-realtime rollout restart deploy/market-worker`。
3. **重叠窗口无损去重**：切换重叠期间，下游 `notify` 通过 `delivery_id` 幂等去重，ClickHouse `ReplacingMergeTree(ingest_version)` 自动吸收重复行，零告警丢失。

### 4.3 Flink 流作业回滚（基于 Savepoint）

Savepoint 与 Checkpoint 桶对齐 `deploy/k8s/40-stateful/operators-cr.yaml`（`s3://hq-flink-ckpt/<job>/savepoints`，`<job>` 为 `tick-rule` 或 `kline`）：

1. 发布前触发 Savepoint：`flink stop -p s3://hq-flink-ckpt/<job>/savepoints/<release-tag> <job-id>`
2. 回滚时用旧版 JAR 从 Savepoint 恢复：`flink run -s s3://hq-flink-ckpt/<job>/savepoints/<release-tag> -d <prev-jar>`

### 4.4 死信与失败事件重放

- `outbox_event` 积压/死信预览与重放：`python3 scripts/ops/replay_dlq.py --mode outbox --limit 100 --dry-run`（确认后加 `--apply`）
- 策略雷达失败 Hook 排查：`python3 scripts/ops/replay_dlq.py --mode radar --limit 50`，或在 PC「Hooks 雷达 → 投递日志」点击单条「重放」。

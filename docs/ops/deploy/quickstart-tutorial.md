# 从零上手实战教程（Quickstart Tutorial）

> 目标：在本地或单机服务器上从零启动 `hq-push-gate`，完成数据库迁移、日频数据与 4 维客观评分流水线运行、端到端冒烟验证，并了解向 K8s（`dev-desktop` → `staging` → `prod`）演进的完整路径。
> 中间件调优与容量规划见 [middleware-guide.md](middleware-guide.md)；轻量生产化说明见 [lite.md](lite.md)。

## 1. 本地工具链前置

| 工具 | 推荐版本 | 用途 |
|---|---|---|
| Go | `1.27`（以 `go.mod` 为准） | 4 个 Go 服务：`hq-gateway`（含 RUM）、`market-worker`、`ws-gateway`、`notify`（含 Outbox） |
| JDK + Maven | `JDK 21`（Temurin）+ Maven 3.9+ | `services/rule-core`、`biz-service`、`flink` |
| Python + `uv` + `ruff` | `Python 3.13` | `services/ai-query`、迁移校验、回填与日频脚本 |
| Node.js + npm | `Node 24` | `web/`（PC / H5 / Admin 前端工作台） |
| Docker / Compose | Docker Engine 24+ / Compose v2 | 本地中间件与轻量/全量容器编排 |
| `kubectl` / `kustomize` / `buf` | K8s 1.28+ / `buf` CLI | 清单渲染校验与 Protobuf Lint/生成 |

一键检查版本：

```bash
go version && java -version && mvn -v | head -n 1
python3 --version && ruff --version && node -v && npm -v
docker compose version && kubectl version --client && buf --version
```

## 2. `.env` 配置与本地密钥生成

复制模板并生成随机开发密钥（**禁止提交 `.env` 或复用占位符到生产环境**）：

```bash
cp .env.example .env

# 生成 AES-256-GCM 主密钥（k1=<64 位十六进制>）
echo "HQ_MASTER_KEYS=k1=$(openssl rand -hex 32)"

# 生成 JWT 密钥（>= 32 字节）与多服务共用内部令牌
echo "HQ_JWT_SECRET=$(openssl rand -base64 32)"
echo "INTERNAL_TOKEN=$(openssl rand -hex 24)"
```

将上述值填入 `.env` 对应字段：

- `HQ_MASTER_KEYS`：加密存储用户通知渠道密钥、`api_developer_config.app_secret` 与 LLM API Key（`biz-service` / `ai-query` / `notify` 需保持一致）。
- `HQ_JWT_SECRET` / `WS_GATEWAY_JWT_SECRET`：HS256 JWT 签名密钥（≥ 32 字节），本地全量模式需与 `deploy/apisix/apisix.yaml` 对齐；轮换规范见 [secrets-rotation.md](../security/secrets-rotation.md)。
- `HQ_INTERNAL_TOKEN` / `NOTIFY_INTERNAL_TOKEN` / `WS_GATEWAY_INTERNAL_TOKEN` / `HQ_GATEWAY_INTERNAL_TOKEN`：内部服务鉴权令牌（离线评分脚本通过 `INTERNAL_TOKEN` 触发 `ai-query` 缓存刷新）。
- 若启用 `--profile obs`，须设置非空 `GF_SECURITY_ADMIN_PASSWORD`（Grafana 为空会 fail-fast 退出）。

加载环境变量到当前 Shell：

```bash
set -a && source .env && set +a
```

## 3. 启动基础设施（Lite 单机 vs Full 全量）

### 3.1 轻量单机模式（`docker-compose.lite.yml`，推荐新手起步）

三件套总内存上限 **768 MB**（面向 2C4G~4C8G 主机）：PostgreSQL 18（`192m`，`max_connections=60`、`shared_buffers=64MB`、`work_mem=2MB`）、Redis 8.2（`64m`，`maxmemory 48mb`）、ClickHouse 26.8（`512m` + `deploy/clickhouse/lite-config.xml`）。端口仅绑定 `127.0.0.1`：

```bash
make up-lite
# 等价命令：docker compose -f deploy/docker-compose.lite.yml up -d
docker compose -f deploy/docker-compose.lite.yml ps
```

### 3.2 全量分布式模式（`docker-compose.yml`）

需要实时 Tick → Kafka 4.4 → `market-worker`（默认 `MARKET_WORKER_COMPUTE_MODE=go` 内置实时计算引擎；按需 `--profile flink` 叠加 Flink 2.3.1）→ `ws-gateway`、APISIX 3.21.0 网关或全套可观测栈时启用对应 profile：

```bash
# 核心底座（PG 18 + Redis 8.2 + Kafka 4.4 KRaft + ClickHouse 26.8）
make up

# 按需叠加 profile（obs / edge / flink / status）
docker compose -f deploy/docker-compose.yml --profile obs --profile edge --profile flink up -d
```

常用宿主机端口（`127.0.0.1`）：PG `23001`、Redis `23002`、Kafka `23003`、CK HTTP `23004` / Native `23005`、Flink UI `23006`、Prometheus `23007`、Grafana `23008`、APISIX HTTP `23010` / HTTPS `23011`、OTel gRPC `23034` / HTTP `23035`、Tempo `23036`、Loki `23037`、`hq-gateway` `23021`（含 `/api/v1/rum`）、`market-worker` `23022`、`notify` `23023`、`ws-gateway` `23024`、`biz-service` `23026`、`ai-query` `23041`。

## 4. 数据库 `0001_` 基线迁移与校验

仓库采用 4 位零填充数值命名（PostgreSQL `migrations/postgres/0001_init.sql` 与 ClickHouse `migrations/clickhouse/0001_init.sql`，含 90 天 TTL 的 `alert_event_detail` 归档表），`scripts/migrate/apply.sh` 强制按十进制解析版本号（`10#`）并校验 SHA-256 checksum。详见 [migrations.md](migrations.md)。

```bash
# 1. 静态门禁：校验 PG / ClickHouse 命名规范、连续版本与事务约束
python3 scripts/migrate/verify_migrations.py

# 2. 预检迁移状态与预览待执行文件（只读）
PGPASSWORD=hqpush CH_URL=http://127.0.0.1:23004 CH_PASSWORD=hqpush \
  bash scripts/migrate/apply.sh --target all --status
PGPASSWORD=hqpush CH_URL=http://127.0.0.1:23004 CH_PASSWORD=hqpush \
  bash scripts/migrate/apply.sh --target all --dry-run

# 3. 执行全部迁移（PostgreSQL + ClickHouse）
PGPASSWORD=hqpush CH_URL=http://127.0.0.1:23004 CH_PASSWORD=hqpush \
  bash scripts/migrate/apply.sh --target all

# 4. 完整性校验（防漂移与篡改）
PGPASSWORD=hqpush CH_URL=http://127.0.0.1:23004 CH_PASSWORD=hqpush \
  bash scripts/migrate/apply.sh --target all --verify
```

> 迁移必须直连主库（本地 `127.0.0.1:23001`，K8s `pg-hq-rw.ns-infra.svc:5432`），不要走 PgBouncer 连接池。

## 5. 启动核心业务服务与前端

Lite 模式仅需启动 `biz-service`、`ai-query` 与前端工作台（新开终端分别运行）：

```bash
# 终端 1：安装共享规则核心并启动 biz-service（:23026）
(cd services/rule-core && mvn -q -DskipTests install)
(cd services/biz-service && mvn spring-boot:run)

# 终端 2：启动 ai-query 选股与评分引擎（:23041）
(cd services/ai-query && python3 -m uvicorn app.main:app --host 127.0.0.1 --port 23041)

# 终端 3：首次安装依赖并启动 PC 前端（:23031；H5 用 make web-dev-h5，Admin 用 make web-dev-admin）
make web-install && make web-dev-pc
```

如需运行**全量实时行情与预警链路**（§3.2 底座启动后），额外打开终端启动 4 个 Go 服务（`market-worker` 默认 `MARKET_WORKER_COMPUTE_MODE=go`）：

```bash
make run-hq-gateway      # :23021（含 POST /api/v1/rum）
make run-market-worker   # :23022（推送 + CK 入库 + 可插拔 go|flink 计算引擎）
make run-notify          # :23023（内置 Outbox 中继 + 多端点 Hooks）
make run-ws-gateway      # :23024（64 分片 Hub + ws-ticket）
```

## 6. 手工跑通日频数据与 4 维客观评分流水线

全市场 4 维评分（基本面 / 资金 / 公告新闻 / 行为风格）为纯统计确定性计算（零 LLM 调用，Winsorize 1%/99% + 分位数 0..100），结果写入 ClickHouse `stock_daily_score` 与 PostgreSQL `symbol_score_latest`，仅作公开数据客观统计展示。

```bash
# 1. 同步 A 股标的元数据与基本面 → PG symbol_meta
HQ_PG_HOST=127.0.0.1 HQ_PG_PORT=23001 HQ_PG_PASSWORD=hqpush \
  python3 scripts/backfill/sync_symbol_meta.py

# 2. 计算日频技术指标宽表 → CK stock_daily_indicator
#    若当前仅有 1m K 线（kline_local），追加 --rollup-kline 先聚合日线
HQ_CLICKHOUSE_URL=http://127.0.0.1:23004 HQ_CLICKHOUSE_PASSWORD=hqpush \
  python3 scripts/daily/compute_daily_indicators.py --rollup-kline --days 5

# 3. 同步公开公告元数据 → PG symbol_event_daily（支持 --dry-run 预览）
HQ_PG_HOST=127.0.0.1 HQ_PG_PORT=23001 HQ_PG_PASSWORD=hqpush \
  python3 scripts/daily/sync_announcements.py --days 7

# 4. 计算 4 维日频客观评分 → CK stock_daily_score + PG symbol_score_latest
#    设置 HQ_AI_INTERNAL_URL + INTERNAL_TOKEN 后会自动触发 ai-query 快照缓存刷新
HQ_PG_HOST=127.0.0.1 HQ_PG_PORT=23001 HQ_PG_PASSWORD=hqpush \
HQ_CLICKHOUSE_URL=http://127.0.0.1:23004 HQ_CLICKHOUSE_PASSWORD=hqpush \
HQ_AI_INTERNAL_URL=http://127.0.0.1:23041 INTERNAL_TOKEN="${HQ_INTERNAL_TOKEN}" \
  python3 scripts/daily/compute_daily_scores.py --batch-size 250
```

验证评分接口与内部缓存刷新：

```bash
# 手工触发 ai-query 内存快照缓存刷新（需 X-Internal-Token）
curl -fsS -X POST http://127.0.0.1:23041/internal/v1/ai/cache/refresh \
  -H "X-Internal-Token: ${HQ_INTERNAL_TOKEN}" | jq .

# 查询贵州茅台（600519）4 维客观评分与历史趋势（统一路由至 ai-query）
curl -fsS "http://127.0.0.1:23041/api/v1/scores/A_SHARE/600519?days=30" | jq .
# 批量查询多标的评分
curl -fsS -X POST "http://127.0.0.1:23041/api/v1/scores/batch" \
  -H 'Content-Type: application/json' -d '{"market":"A_SHARE","symbols":["600519","000001"]}' | jq .
```

> K8s 生产环境对应 `deploy/k8s/30-jobs/`（部署在 `ns-offline`）中的定时任务（Asia/Shanghai 工作日）：`sync-symbol-meta`（`08:30 / 15:30`）、`kline-reconcile`（`15:30`）、`compute-daily-indicators`（`15:45`）、`sync-announcements`（`17:45`）、`compute-daily-scores`（`18:00`）。

## 7. E2E 冒烟与全量自动化校验

```bash
# 端到端冒烟（零第三方依赖；先 --dry-run 查看检查项）
python3 scripts/ops/smoke_e2e.py --dry-run
python3 scripts/ops/smoke_e2e.py --mode lite
# 全量模式（启用 Kafka/Flink/WS/Notify 后）
python3 scripts/ops/smoke_e2e.py --mode full --webhook-url https://example.com/hook

# 全栈构建与质量门禁
make check
python3 scripts/migrate/verify_migrations.py
python3 scripts/docs/check-links.py
python3 scripts/security/check-file-lines.py
python3 scripts/security/check-clean-v1.py
python3 scripts/security/check-k8s-hardening.py
python3 scripts/security/check-apisix-sync.py
bash scripts/security/verify-pins.sh
```

## 8. K8s 部署演进（`dev-desktop` → `staging` → `prod`）

含 `configMapGenerator` 的目录（`30-jobs`、`40-stateful`、`overlays/staging`、`overlays/prod`）渲染时必须加 `--load-restrictor=LoadRestrictionsNone`：

```bash
# 1. 本地 Docker Desktop 单节点回归（复用宿主机 Compose 底座 + 40-obs-local）
kubectl kustomize deploy/k8s/overlays/dev-desktop >/dev/null
kubectl apply -k deploy/k8s/overlays/dev-desktop

# 2. 预发环境渲染与发布（先完成前置 Operator 安装，见 deploy/k8s/README.md）
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/staging >/dev/null
kubectl apply -k deploy/k8s/overlays/staging

# 3. 生产环境渲染与发布（不含 40-obs-local；密钥经 External Secrets 注入）
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/prod >/dev/null
kubectl apply -k deploy/k8s/overlays/prod
```

完整发布顺序、`MARKET_WORKER_COMPUTE_MODE=go → flink` 零停机 3 步切换、Savepoint 与回滚步骤见 [release-rollback.md](../runbooks/release-rollback.md)。

## 9. 常见排障 FAQ

| 现象 | 原因 | 处理 |
|---|---|---|
| `apply.sh` 报 `CHECKSUM MISMATCH` 或 `DRIFT` | 已应用迁移文件被修改，或 DB 存在仓库缺失的历史版本 | 禁止修改已应用文件；还原原文件并通过新增 `0002_<slug>.sql` 变更 |
| ClickHouse 容器在 Lite 模式下重启/OOM | 未挂载 `lite-config.xml` 或宿主机可用内存不足 | 检查 `docker compose -f deploy/docker-compose.lite.yml config` 挂载，并确认 `mem_limit: 512m` |
| `POST /internal/v1/ai/cache/refresh` 返回 `401` | `X-Internal-Token` 缺失或与 `ai-query` 环境不一致 | 确认 `.env` 已 `source`，且 `INTERNAL_TOKEN` 与 `HQ_INTERNAL_TOKEN` 匹配 |
| `GET /api/v1/scores/A_SHARE/600519` 返回 `404` | 尚未执行 `compute_daily_scores.py` 或未刷新快照 | 按 §6 顺序执行 `sync_symbol_meta.py` → `compute_daily_indicators.py` → `compute_daily_scores.py` 并触发刷新 |
| `kustomize build` 报 `file is not in or below` | 缺少 `--load-restrictor=LoadRestrictionsNone` | 对 `30-jobs`、`40-stateful`、`overlays/{staging,prod}` 追加该参数 |
| `grafana` 启动立即退出 | `GF_SECURITY_ADMIN_PASSWORD` 为空 | Compose 设置环境变量；K8s 预先创建 `ns-infra/grafana-admin` Secret |
| `ai-query` 报 `X-User-Id` 配额串户 | 未配置可信代理 CIDR | 在 `staging`/`prod` 通过 `patch-ai-trusted-proxies.yaml` 注入真实 Pod CIDR |

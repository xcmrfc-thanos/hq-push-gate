# Changelog

本项目遵循 [Semantic Versioning](https://semver.org/) 与 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 规范。
版本号单一事实源为仓库根目录 [VERSION](VERSION)，发布镜像使用不可变 tag `v<semver>-<short-sha>`（禁止覆盖式 `latest`）。

## [Unreleased]

### Changed
- **全栈主键统一 UUIDv7（ADR-044）**：PostgreSQL 业务主键与引用列（`migrations/postgres/V1__init.sql` 基线）统一为 `UUID DEFAULT uuidv7()`，标准带横线小写字符串；Proto `RuleMsg.rule_id` / `AlertEvent.rule_id` / `AlertDelivery.user_id`、JWT `uid` claim、WS `ruleId`、Go/Java/Python 服务与 PC/H5/Admin 前端类型同步改为字符串；`alert_cursor_seq` 补拉游标保持 BIGINT。
- **文档同步**：`docs/03` 新增 ADR-044，`docs/04` / `docs/10` / `docs/11` / `docs/12` / `docs/13` 与 `README.md` 更新主键与 JWT claim 口径。

---

## [v0.2.0] - 2026-12-15

### 核心定位演进（docs/14 & ADR-043）
- 聚焦 **AIQuery（对话式分析与智能选股）+ Hooks 订阅（实时监听与多端点推送）** 双核，明确不做交易。

### Added
- **AI 智能选股 v3**：多轮上下文对话筛选（`/api/v1/ai/parse`、`/api/v1/ai/query`、`/api/v1/ai/screen`）、盘面摘要 `/api/v1/ai/summary`、全市场快照与日频技术指标宽表（`stock_snapshot_latest` / `stock_daily_indicator`）、静态与基本面过滤（排除 ST / 板块 / 行业 / PE / PB / 市值 / 换手率 / 量比）与命中理由回填。
- **Hooks 策略雷达与多端点平台**：动态选股池策略雷达（`strategy_radar` / `radar_trigger_log`）支持新入池/离池差集触发；多端点管理（`user_webhook_endpoint` 支持 Webhook / 飞书 / 钉钉 / 企业微信）、Mustache 自定义模板渲染、交易时段门控与单条失败投递重放。
- **Flink 规则引擎增强**：支持 `all/any` 组合条件与规则生命周期（`once` / `session` / `expire_at`）。
- **数据库与版本治理**：
  - `migrations/postgres/V1__init.sql` 合并 21 张业务表至 PostgreSQL 18 基线（`JSONB` / `TIMESTAMPTZ` / `IDENTITY` / `set_updated_at()`）。
  - `scripts/migrate/apply.sh` 升级支持 PostgreSQL + ClickHouse 统一迁移、`SHA-256` 篡改阻断、`--status` / `--verify` / `--dry-run`。
  - 新增 `scripts/migrate/verify_migrations.py`、`VERSION`、`CHANGELOG.md` 与 `.github/workflows/release.yml` 不可变镜像发版流水线。
- **生产就绪收口（P0-1/3/4/6/8）**：APISIX 路由补齐、K8s NetworkPolicy 网络隔离（防 Webhook DNS 重绑定 SSRF）、全服务 `/metrics` 与探针、`staging`/`prod` Kustomize Overlay、CloudNativePG PostgreSQL 18 集群 CR 与运维回滚手册。

### Changed
- **OLTP 数据库全量切换至 PostgreSQL 18（ADR-043）**：Go 切换 `pgx/v5`、Java `biz-service` 切换 `org.postgresql:postgresql`、Python `ai-query` 与运维脚本切换 `psycopg 3.3.10` + `psycopg-pool`。
- **缓存升级至 Redis 8（`redis:8-alpine`）**：同步更新 Compose 与 K8s RedisCluster CR。
- **前端工作台升级**：PC 与 H5 升级为对话式 AI 选股 + 独立 Hooks 雷达工作台；修复 Vite 8 Rolldown 函数式 `manualChunks` 构建配置。

### Security
- `HQ_PROFILE=prod` 下关闭 FastAPI Swagger/OpenAPI 文档面，422 参数校验错误统一收口为 `{code: 40001, msg}` 信封。
- `ws-gateway` 补齐标准协议错误帧；`outbox_event` / `radar_trigger_log` 新增受控死信重放脚本 `scripts/ops/replay_dlq.py`。

---

## [v0.1.0] - 2026-09-15

### Added
- 完成 U0~U2 全链路闭环（B16~B24）：多源行情接入（`hq-gateway`）、Kafka 4.1 流总线、Flink 1.20 实时规则与 K 线聚合、`quote-push` 快照扇出、`ws-gateway` 长连接权益差频、`notify` 四渠道投递与补拉 ACK、`biz-service` 业务与开放平台 AK/SK、`ai-query` 初版 NL2Condition 与 PC/H5/Admin 三端前端。
- 安全底座：BCrypt 口令哈希、JWT access/refresh 双令牌与 `jti` 吊销、AES-256-GCM 凭据加密与 CI 四门禁。

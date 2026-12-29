# AI 选股与 Hooks 订阅核心方案

> **产品定位**：以 **AIQuery（分析与选股）** + **Hooks 订阅（实时监听与多端点推送）** 为双核心，**不做实盘交易**。
> **版本**：`v1.0.0`（2026-12 定型）；冻结契约见 [03-data-and-contracts.md](../architecture/03-data-and-contracts.md)，安全与鉴权规范见 [05-security-and-api.md](../architecture/05-security-and-api.md)，架构决策见 [07-adr.md](../architecture/07-adr.md) 与 [08-adr-v1-perf-scoring.md](../architecture/08-adr-v1-perf-scoring.md)。

---

## 1. 产品聚焦与边界

### 1.1 双核心定位

| 核心模块 | 对标体验 | 解决的用户问题 | 核心交付物 |
|---|---|---|---|
| **AIQuery（分析与选股）** | 同花顺问财 / 东方财富妙想 / TradingView Screener | 用自然语言或多轮对话快速筛选标的、通过积木条件精细微调、查看客观盘面统计与命中依据 | NL2DSL 解析、多维度选股宽表、条件编排器、30 天频次预览、多轮追问、盘面客观归纳 |
| **Hooks 订阅（监听与推送）** | TradingView Alert Webhook / GitHub Webhooks / 盯盘雷达 | 把选股条件或个股监控转化为 7×24 自动化监听，触发即经 Webhook / 飞书 / 钉钉 / 企业微信 / 邮件 / 短信 / WS 推送 | 标的级规则（Flink 实时）、策略级雷达（动态选股池）、单表多端点、12 变量模板预览、Test Ping、投递日志与重放 |

### 1.2 明确边界（不做清单）

- **不做实盘交易、下单接口、撮合、订单簿、资金托管或券商账户代管**；
- **不做投资建议、收益预测或“买卖点指引”**；AI 解释、盘面归纳与四维客观评分仅基于公开历史与行情数据做客观统计汇总，附固定免责声明；
- **商业化保持技术闭环口径**（不接真实支付收款），套餐配额、权益差频与计量作为风控防线交付。

---

## 2. 数据库与 OLAP 演进策略

- **关键事实**：盘中实时选股查的是 **全市场 ~5,300 只标的的当前宽表**（`stock_snapshot_latest`）和 **近 1~2 年日频指标宽表**（`stock_daily_indicator`），不在选股查询中全表扫描数十亿行原始 tick。
- **当前架构（`v1.0.0`）**：
  - OLTP 业务主库：PostgreSQL `18`（原生 `BOOLEAN` / `JSONB` / UUIDv7，基线 `migrations/postgres/0001_init.sql`）；
  - OLAP 宽表、历史时序与 90 天告警归档：ClickHouse `26.8`（基线 `migrations/clickhouse/0001_init.sql`，含 `alert_event_detail` 90 天 TTL），10~50ms 选股响应；
  - 热状态与缓存：Redis `8.2`（K8s `RedisReplication` + `RedisSentinel`）；
  - 无常驻 Apache Doris：主仓库已移除 Doris 运行时与迁移（ADR-052）；未来若需要跨多维表 BI 分析，可在外部按需部署 Doris 并通过 ClickHouse / PostgreSQL External Catalogs 零侵入挂载。
- **升级逃生门**：仅当数据模型扩展至 6+ 张独立维度表且需要高频 Primary Key 实时 Upsert + AI 多表 Join 时，按 [07-adr.md](../architecture/07-adr.md)（ADR-047）在 StarRocks 与 Apache Doris 中**二选一** POC 评估后立项；不长期维护多套重叠分析栈。

---

## 3. 已交付核心能力（`v1.0.0`）

### 3.1 AIQuery 智能选股引擎（`services/ai-query`）

| 能力维度 | `v1.0.0` 实现 |
|---|---|
| 条件白名单 | **20 类参数化条件**（实时行情 + `ABOVE_MA`/`VOL_RATIO_ABOVE`/`AMPLITUDE_ABOVE`/`CONSEC_DOWN`/`MACD_DEATH`/`LIMIT_UP` 等日频指标 + 2 层 `all/any` 组合树） |
| 排序与过滤 | **16 种排序**（6 基础行情 + 10 扩展基本面/指标排序，缺失值沉底）+ **14 项板块/基本面/资金流过滤**（ST 剔除、板块、行业、概念、PE/PB/ROE/市值/换手等） |
| 解析与频次预览 | `POST /api/v1/ai/parse` 纯解析分离（入参 `{"q":"..."}`，避免双查 CK）；L0 `fast_parser.py` 确定性快路径免 LLM；`POST /api/v1/ai/preview-frequency`（15m Redis 缓存）返回近 30 天日均/最大/最小命中频次 |
| 内存快照与缓存 | **~3 MB 进程内全市场快照**（`MarketSnapshotStore` 原子替换：2s Redis `snap:*` 热刷 + 5m PG/CK 温刷 + `POST /internal/v1/ai/cache/refresh` 即时预热）；`/ai/chat` 结果缓存；异步 `FewshotRepo` 飞轮 |
| 多轮对话与总结 | `POST /api/v1/ai/chat` 结果感知增量追问与客观盘面统计汇总；`HQ_PROFILE=prod` 下关闭 Swagger/OpenAPI 文档面 |
| 熔断与追踪 | 多渠道 LLM 网关（加权轮询 + 熔断故障转移 + 全局/用户/IP 原子日配额）；`ClickHouseCircuit`（捕获 `BaseException` 安全释放 `HALF_OPEN`）；并发 `/readyz`；轻量 OTLP/HTTP 追踪导出器 |
| 共享夹具 | 4 份跨语言条件夹具 `proto/fixtures/conditions/{valid_rule,invalid_rule,valid_query,invalid_query}.json` |

### 3.2 日频四维客观评分（`ADR-050`）

> 定位：纯统计、零 LLM 的日终横截面分位计算（`scripts/daily/compute_daily_scores.py`，K8s CronJob 工作日 `18:00` Asia/Shanghai），**严禁作为操作指引**。

| 维度 | 字段键 | 客观统计口径（1%/99% Winsorize 缩尾 → `0..100` 分位） | 数据表 |
|---|---|---|---|
| **基本面** | `fundamental` | 同行业（≥ 5 只，否则全市场）ROE（正向）、PE_TTM（反向）、PB（反向）分位 + 市值稳定性 + 非 ST 标识 | `symbol_meta` |
| **资金面** | `capital` | 近 1/3/5 日主力净流入与净流入占比、`vol_ratio_5d`、`turnover_rate` 分位 | `symbol_fundflow_daily` + `stock_daily_indicator` |
| **消息面** | `news` | 近 7 日公告/事件分类计数规则打分（基线 `50.0`，`+6.0 / -8.0` 截断至 `[0,100]`），附最多 5 条引用 | `symbol_event_daily` |
| **历史股性** | `behavior` | 近 120 日波动率、最大回撤、平均振幅、涨停天数与成交量稳定性，显式标记 `nature: "neutral_style_profile"`（中性风格画像，无方向含义） | `stock_daily` |

- **透明可调**：默认四维等权 `25/25/25/25`，前端支持用户自定义权重实时重算综合分并展开全部子因子分位（`factors_json`）。
- **统一查询接口（`services/ai-query`）**：`GET /api/v1/scores/{market}/{symbol}?days=30`（3 MB 快照优先 + PG 回退 + CK `stock_daily_score` 历史曲线）与 `POST /api/v1/scores/batch`（最多 200 标的，快照优先 + 单次 PG `ANY` 回退）；旧 AI 前缀评分路由与 `biz-service` 重复评分接口已移除（ADR-052）。
- **零诱导免责声明**：所有接口与 UI 卡片固定展示：“以上统计与评分仅基于公开历史与行情数据客观计算，供自行参考，不构成任何投资建议。”

### 3.3 Hooks 订阅、策略雷达与多端点引擎（`biz-service` + `rule-core` + `notify`）

| 能力维度 | `v1.0.0` 实现 |
|---|---|
| 共享规则核心 | 纯 Java 模块 `services/rule-core`（`hq-rule-core`），统一规则解析、校验、交易日历与策略语义 |
| 业务服务栈 | `services/biz-service` 基于 **Spring Boot `4.1.4`** + Java `21` LTS，出站 HTTP 统一为 JDK `21` `HttpClient` |
| 单表多端点模型 | 统一使用单表 **`user_webhook_endpoint`** 管理自定义 Webhook（HMAC v2）/ 飞书 / 钉钉 / 企业微信多端点，支持规则与策略雷达多对多绑定 |
| 12 个统一模板变量 | `event_type`、`market`、`trigger_time`、`symbol`、`name`、`price`、`pct`、`title`、`detail`、`radar_name`、`count`、`symbols_text` |
| 防轰炸与可靠性 | 用户级/端点级静默时段 DND（`quiet_hours_json`）、突发聚合窗口（`batch_window_sec` + 50 条上限 + 停机 Drain 零丢弃）、端点健康度自动降级（连续失败 ≥10 → `degraded`，成功自动恢复 `healthy`） |
| 试跑、预览与重放 | `POST /api/v1/rules/dry-run`、批量启停 `/batch-status`、`POST /api/v1/hooks/endpoints/preview-template`、Test Ping（SSRF 校验 + 禁重定向）、策略雷达 `exit` 失败保底重试、死信重放 `scripts/ops/replay_dlq.py` |
| 流式规则与推送 | 可插拔实时计算引擎（`MARKET_WORKER_COMPUTE_MODE=go|flink`：`market-worker` Go 引擎默认用于 Compose/`dev-desktop`，Flink `2.3.1` 用于 `staging`/`prod`，共享 `valid_rule.json`/`invalid_rule.json` 夹具）；`notify` 内置 Outbox 中继；`ws-gateway` 一次性 `POST /api/v1/auth/ws-ticket`、`sub_ack` 与 RTT `ping`/`pong` |

### 3.4 前端工作台与交付门禁

- **PC / H5 / Admin**：PC 端涵盖 `ScreenFilters` 可视化面板、动态指标列、8 套精选模板、CSV 导出（BOM/防公式注入）、对话撤回、K 线叠加均线与预警横线；H5 同步多轮对话与微盘摘要；`@hq/web-core` 统一共享 `watchlistStore`；Admin 覆盖渠道、LLM、Few-shot、质量报表、套餐、用户治理与指标概览。
- **CI/CD 与镜像矩阵**：全量采用 **GitHub Actions**（`.github/workflows/ci.yml` + `.github/workflows/release.yml`），产出 **11 个不可变镜像**（`hq-gateway`、`market-worker`、`notify`、`ws-gateway`、`ai-query`、`web`、`biz-service`、`flink-jobs`、`db-backup`、`db-migrate`、`status-page`），8 份生产 Dockerfile 全量钉 SHA-256 digest，集成 Trivy 扫描、Syft CycloneDX SBOM 与 cosign 签名。

---

## 4. 运维闭环与可观测能力

- **受控回放与对账**：`scripts/ops/replay_kafka_ticks.py`（默认 dry-run、`replay-` 隔离消费组、时间窗/限速/审计）、`scripts/reconcile/kline_reconcile.py`（`1m/5m/15m/60m/1d` 多周期对账）、`scripts/ops/smoke_e2e.py`（端到端冒烟）。
- **背压、RUM 与端点健康指标**：`market-worker`（保留兼容指标名 `quote_push_queue_depth`、`quote_push_tick_e2e_latency_ms` 与 `ingest_*`）、`hq-gateway`（`rum_*`）、`ws_slow_consumer_drops_total`、`ws_push_e2e_latency_ms`、`notify_skipped_quiet_hours_total`、`notify_endpoint_degraded_total`、`notify_dispatch_queue_full_total`，告警配置见 [observability.md](../ops/observability/observability.md)。
- **W3C 全链路追踪**：跨 Go / Java / Python / Flink 统一传播标准 W3C `traceparent`。

---

## 5. 架构演进边界与后续清单

| 方向 | 当前状态 | 演进触发条件 |
|---|---|---|
| 分层存储与冷归档 | PG `18` / CK `26.8` / Redis `8.2` / Kafka `4.4` / S3 备份与 Flink 状态（`tick_local` TTL 12m） | 数据量增长后落地 CK `kline_local` TTL → S3 冷归档 |
| 事件路径纪律 | Kafka 为唯一实时总线；Debezium 仅可选对账 | 不使用 DB/CDC 驱动行情或告警热路径 |
| 未采用组件 | OceanBase / Oracle / StarRocks / Kdb+ / DolphinDB / Aeron / UDP Multicast / SBE / FPGA / RDMA / 内存撮合订单簿 | 仅在满足 [07-adr.md](../architecture/07-adr.md)（ADR-047）触发线时立项 POC 并新增 ADR |
| 外部云侧验证 | 真实云账号 Terraform/CNPG/Strimzi/Flink Operator、域名 ACME 证书、多地域拨测与集群百万连接压测 | 上线前在目标生产集群执行并按 [release-rollback.md](../ops/runbooks/release-rollback.md) 验收 |

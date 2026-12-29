# Changelog

本项目遵循 [Semantic Versioning](https://semver.org/) 与 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 规范。
版本号单一事实源为仓库根目录 [VERSION](VERSION)，发布镜像使用不可变 tag `v<semver>-<short-sha>`（禁止覆盖式 `latest`）。

## [1.0.0] - 2026-12-29

首个正式生产发布版本：完成 **AIQuery 智能选股**、**策略雷达与多端点 Hooks 订阅推送**、**实时行情扇出与 Flink 流式预警** 全栈架构定型与安全、可靠性、可观测性加固。

### Added
- **AI 智能选股引擎（`services/ai-query`）**：
  - Python `3.13` + FastAPI 多渠道 LLM 网关（加权轮询、熔断故障转移、原子全局/用户/IP 日配额、`jti` 吊销校验）。
  - 20 类白名单条件（实时行情 + MA/MACD/RSI/阶段新高/连涨跌等日频指标 + 2 层 `all/any` 组合）全参数化绑定直查 ClickHouse `stock_snapshot_latest` 与 `stock_daily_indicator` 宽表。
  - 16 种排序（6 基础行情 + 10 基本面/指标扩展，缺失值沉底）、14 项板块/基本面/资金流过滤、`POST /api/v1/ai/parse` 纯解析分离、`POST /api/v1/ai/preview-frequency` 近 30 天频次预览、结果感知多轮对话追问 `/api/v1/ai/chat` 与客观盘面汇总（附免责声明）。
  - 内置轻量 OTLP/HTTP 追踪导出器（`services/ai-query/app/infrastructure/otlp_exporter.py`）、`ClickHouseCircuit`（捕获 `BaseException` 安全释放 `HALF_OPEN`）与并发 `/readyz`。
  - **~3 MB 进程内全市场快照**（`MarketSnapshotStore`：2s Redis `snap:*` 热刷 + 5m PG/CK 温刷 + `POST /internal/v1/ai/cache/refresh` 即时刷新）、L0 确定性快速解析器（`fast_parser.py`）、`/ai/chat` 结果缓存、15m 频次预览缓存与异步 `FewshotRepo` 飞轮（ADR-049）。
  - **日频四维客观评分引擎**（`scripts/daily/compute_daily_scores.py` + `sync_announcements.py`）：纯统计零 LLM 横截面分位（基本面/资金面/消息面/历史股性中性画像），由 `services/ai-query` 统一暴露 `GET /api/v1/scores/{market}/{symbol}?days=30` 与 `POST /api/v1/scores/batch`（最多 200 标的，快照优先 + PG 回退 + `SCORE_DISCLAIMER`，ADR-050/ADR-052）。
- **规则共享核心与流式计算（`services/rule-core` + `services/biz-service` + `services/flink`）**：
  - 新增纯 Java 共享模块 `services/rule-core`（`hq-rule-core`），统一规则解析、校验、交易日历与策略语义，消除 `biz-service` 与 `flink` 规则逻辑分叉。
  - 4 份跨语言条件夹具 `proto/fixtures/conditions/{valid_rule,invalid_rule,valid_query,invalid_query}.json` 作为单测单一事实源。
  - Flink `2.3.1` `KeyedCoProcessFunction` 分片规则匹配（`ProtoTypeSerializer` 去 Kryo、`rule_bcast` 日志压缩、`withIdleness` 定时状态清理、`once` 自动回写闭环）、滑动窗口 `SPIKE` 检测、Watermark 防乱序 1m K 线跨窗口差值聚合与 Checkpoint 恢复测试。
  - `services/biz-service` 升级至 Spring Boot `4.1.4` + Java `21` LTS，出站 HTTP 客户端统一为 JDK `21` `HttpClient`；支持规则试跑 `POST /api/v1/rules/dry-run`、批量启停、策略雷达动态池与 `exit` 失败重试、端点模板预览及管理端用户治理与审计闭环。
- **实时行情扇出、可靠推送与多端点 Hooks（精简 4 个 Go `1.27.4` 服务矩阵，ADR-052/ADR-053）**：
  - `services/hq-gateway`（`:23021`）：多源容灾接入（`FailoverSource` + 东财实时源 + 模拟压测源）、整批 `kafkax.PublishProtoBatch` 写入、有界 LRU 限流器，并内置前端 RUM 上报端点 `POST /api/v1/rum`（两段式 SLRU+TTL 按 IP 限流、`rum_*` 指标）。
  - `services/market-worker`（`:23022`）：整合 200ms 合并刷 Redis `8.2` 快照与 64 固定槽位扇出、ClickHouse 批量缓冲入库（`tick_local`/`kline_local`/90 天 `alert_event_detail` 归档，熔断重连健康恢复）及**可插拔 Go 轻量实时规则与 1m K 线计算引擎**（`MARKET_WORKER_COMPUTE_MODE=go|flink`，与 Java `rule-core`/Flink 共享 `proto/fixtures/conditions/{valid,invalid}_rule.json` 夹具；Compose/`dev-desktop` 默认 `go`，`staging`/`prod` 默认 `flink`）。
  - `services/ws-gateway`（`:23024`）：64 分片 Hub、一次性 60s `POST /api/v1/auth/ws-ticket`（`tk_` 票据）、权益差频（cache miss 回源 `/internal/v1/entitlement/{uid}`）、消费侧租约 fencing 校验、`sub_ack` 与 RTT `ping`/`pong` 帧、慢消费者丢弃指标及优雅排空停机。
  - `services/notify`（`:23023`）：统一 12 个 Hook 模板变量（`event_type`、`market`、`trigger_time`、`symbol`、`name`、`price`、`pct`、`title`、`detail`、`radar_name`、`count`、`symbols_text`）；支持 HMAC v2 Webhook / 飞书 / 钉钉 / 企业微信 / 邮件 / 短信多端点；用户级/端点级静默时段 DND、可配置突发聚合窗口（`batch_window_sec` + 50 条上限 + 停机 flush）、端点健康度监控（连续失败 ≥10 置 `degraded`、成功自动恢复）、72h `alert-inbox` 可靠补拉 ACK、有界异步发送队列与 `delivery_id` 幂等去重；内置 Outbox 中继（`FOR UPDATE SKIP LOCKED` 原子认领、乐观锁租约守卫与进程内 `USER_DATA_DELETE` 跨服务注销清理）。
- **数据基线与迁移治理（`migrations/`）**：
  - 统一绿地基线（4 位零填充命名，ADR-051）：PostgreSQL `18` `migrations/postgres/0001_init.sql`（`pg_trgm` 扩展、20 张业务表、新增 `symbol_fundflow_daily` / `symbol_event_daily` / `symbol_score_latest`、`uk_fewshot_question`、清理冗余索引）、ClickHouse `26.8` `migrations/clickhouse/0001_init.sql`（`kline_local` `begin_ts` TTL 与 `ORDER BY`、minmax 跳数索引、`stock_daily` 年分区、`stock_snapshot_latest` 7d TTL、新增 `stock_daily_score` 与 90 天 TTL `alert_event_detail` 归档表）。
  - `scripts/migrate/apply.sh` 与 `scripts/migrate/verify_migrations.py` 支持 advisory lock、SHA-256 checksum 防篡改、base-10 严格排序与漂移预检。
- **前端 Monorepo（`web/`）**：
  - React `19` + Vite + TypeScript + Biome + Vitest（覆盖 `packages/*`、`apps/pc-web`、`apps/h5`、`apps/admin`）。
  - PC 端涵盖行情、AI 选股（`ScreenFilters`/动态指标列/CSV 防公式注入导出/精选模板/多轮对话撤回）、Hooks 雷达、K 线（叠加均线与预警横线）、告警中心、规则管理、个人中心；H5 同步行情/K线/选股/规则/告警；Admin 覆盖渠道/LLM/Few-shot/质量报表/套餐/用户治理/指标概览。
  - `@hq/web-core` 统一共享 `watchlistStore` 与 `QuoteSocket` 引用计数订阅、断线退避重连及限速 ACK。
- **部署、基础设施与运维闭环（`deploy/` + `scripts/`）**：
  - 11 镜像不可变发版矩阵（`hq-gateway`、`market-worker`、`notify`、`ws-gateway`、`ai-query`、`web`、`biz-service`、`flink-jobs`、`db-backup`、`db-migrate`、`status-page`），全部 8 份生产 Dockerfile 钉不可变 SHA-256 digest，集成 Trivy 扫描、Syft CycloneDX SBOM 与 cosign keyless 签名。
  - K8s 清单体系涵盖 `00-platform`、`10-config`、`20-workloads`（含 `ns-realtime`）、`30-jobs`、`40-stateful`（CloudNativePG PG 18、`RedisReplication` + `RedisSentinel`、`Strimzi` Kafka、`Altinity` CK、`FlinkDeployment`、`PgBouncer`、`kafka-exporter:v1.12.0`）、`40-obs-local`、`50-edge`（APISIX 路由与 `ApisixUpstream`、`cert-manager`、`status-page`）及 `overlays/{dev-desktop,staging,prod}`。
  - 拆分为 4 份 Prometheus 告警规则文件（`deploy/observability/prometheus/rules/`），覆盖边缘 SLI、容量/证书/备份、流处理/Kafka lag、背压/端到端延迟、LLM 与通知端点健康。
  - Terraform 模块化 AWS 骨架（`deploy/terraform/`：VPC 可选 `multi_az_nat_gateway`、Route53、RDS PG 18、S3、`backend.tf.example`）。
  - 运维与验证脚本：`scripts/backup/backup.sh`、`scripts/restore/restore.sh`、`scripts/ops/replay_dlq.py`、`scripts/ops/replay_kafka_ticks.py`、`scripts/reconcile/kline_reconcile.py`、`scripts/ops/smoke_e2e.py`，并附回归测试 `scripts/tests/`。

### Changed
- **全链路追踪纯化为 W3C `traceparent`**：跨 Go / Java / Python / Flink 统一采用标准 W3C `traceparent` 上下文传播与 OTel Collector → Tempo 导出。
- **文档体系重组为连续英文 `kebab-case` 布局**：收敛至 `docs/architecture/`（`01-overview.md` 至 `08-adr-v1-perf-scoring.md`）、`docs/product/`（`01-ai-screener-and-hooks.md` 与 `02-plans-and-channels.md`）、`docs/ops/`（`deploy/`、`observability/`、`runbooks/`、`security/`），清理全部历史过程归档并修正断链与事实漂移。
- **根环境模板与自动化门禁**：新增 `.env.example` 与自动化架构/安全/迁移/链接检查脚本；新增 [快速启动教程](docs/ops/deploy/quickstart-tutorial.md) 与 [中间件使用指南](docs/ops/deploy/middleware-guide.md)。
- **全栈热路径性能与前端分包优化**：
  - Go 服务矩阵（`kafkax` 1ms `BatchTimeout`、`resilience` `DoSync`/`DoValueSync`、无锁 Redis RPC、64 分片 `userConns`/`activeConns`、轮转 `SubIndex.Touch`、微批 `KlinePipeline`、有界 `DigestManager`、`SessionAware` 容灾切换、批量 outbox 发布）；
  - Java/Flink（`RadarScheduler` `FOR UPDATE SKIP LOCKED` + JDK 21 虚拟线程 + 5s 去重缓存、`KlineService` 直查 `stock_daily`、`batchUpdateStatus` 批量 SQL、共享 `HttpClient`、Hikari 20；Flink 共享 `ValueState<SpikeSlidingWindow>`、`onceFired` `MapState<String, Long>`、POJO `KlineBaselineState`、`TraceHeaders` 快路径）；
  - Web（rAF 批处理 `upsertQuotes`、单例 `QuoteSocket` `channels`/`onKline`、逐行 `useQuote` 记忆化、Admin 7 个懒加载 Tab 首包 `957 kB → 112 kB`、四维客观评分 UI）。

### Security
- **网关与边缘防伪造**：APISIX `3.21` 对公网 `/api/v1/admin/*` 与 `/internal/*`（除回调 `/internal/hooks/*`）显式返回 403；被动健康检查仅判定 5xx（剔除 429 避免误摘除）；`/api/v1/ai/*` 剥离客户端伪造头后注入经 JWT 校验的 `X-User-Id`；`HQ_TRUSTED_PROXIES` 右向左解析防 XFF 伪造。
- **凭据加密、鉴权与 SSRF 防护**：跨语言 `SecretBox`（AES-256-GCM，`v1:<kid>:...`）统一加密渠道与 Webhook 凭据；JWT `kid` 密钥环与双内部令牌零停机轮换；Refresh token 单次使用轮换与 reuse 族吊销；登录失败锁定、Turnstile 验证码与多维限频；Webhook/IM 出站禁用重定向并执行 IPv4/IPv6 SSRF 校验。
- **供应链与合规隐私**：全仓非 root / 只读根文件系统 / seccomp 安全上下文；PII 日志脱敏、账号数据导出与注销 Outbox 持久清理、90 天发送日志与归档保留期治理。

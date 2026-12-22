# Changelog

本项目遵循 [Semantic Versioning](https://semver.org/) 与 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 规范。
版本号单一事实源为仓库根目录 [VERSION](VERSION)，发布镜像使用不可变 tag `v<semver>-<short-sha>`（禁止覆盖式 `latest`）。

## [Unreleased]

### Added（2026-12 双核产品跃迁与全栈协同收口）
- **AIQuery 体验跃迁（条件 14→20 类 / 排序 6→16 种）**：条件白名单新增 `ABOVE_MA`、`VOL_RATIO_ABOVE`、`AMPLITUDE_ABOVE`、`CONSEC_DOWN`、`MACD_DEATH`、`LIMIT_UP`，共 20 类条件并全部参数化绑定；结果透出全量基本面与日频指标列（名称/行业/概念/市值/PE/PB/换手/量比/振幅/MA/RSI/连涨跌等）；排序白名单扩展至 16 种（6 基础行情 + 10 扩展：振幅/量比/RSI + PE/市值/换手/主力净流入/ROE 等基本面排序，缺失值沉底）；新增 `POST /api/v1/ai/preview-frequency` 近 30 天日均/最大/最小命中频次预览（冻结契约 `{days, avg_daily, max_daily, min_daily, recent:[{date,hits}], note?}`）；结果感知多轮追问写入 `/api/v1/ai/chat` 与 `FEW_SHOTS`，仅做客观统计并附免责声明。
- **选股工作台与共享能力**：PC/H5 补齐可视化 `ScreenFilters` 面板、动态指标列、命中原因/客观盘面总结、气泡对话撤回、结果排序与单次直查；`@hq/shared` 提供 8 套精选选股模板、CSV 导出（BOM/转义/防公式注入）与 v3 条件/过滤/WS 契约；`@hq/web-core` 暴露统一 `watchlistStore`（分组/自选共享）消除 PC/H5 双套 localStorage。
- **订阅推送与 Hooks 引擎强化**：`notify` 落地用户级/端点级静默时段 DND（`quiet_hours_json` 冻结形态，支持跨午夜与时区）、可配置窗口突发聚合合并推送（`batch_window_sec` 默认 0=关闭，10s 仅为前端可选档位；窗口到期/50 条上限/停机 Drain 强制 flush 零丢弃）、端点健康度监控（连续失败 ≥10 置 `degraded` + `last_error_at`，成功自动恢复 `healthy` 清零）与 VIP 日推送上限字段；规则新增 `POST /api/v1/rules/dry-run` 试跑与 `/batch-status` 批量启停，端点新增 `POST /api/v1/hooks/endpoints/preview-template` 模板实时预览；策略雷达 `exit` 失败保底重试；WS 新增 `sub_ack` 确认帧与 `ping`/`pong` 回显 `client_ts` RTT 帧；`ws-gateway` VIP 缓存失效时经 `GET /internal/v1/entitlement/{uid}` 受控回源兜底。
- **遗留清零与运维闭环**：管理端用户治理（搜索/状态过滤/分页 + 禁用/启用审计闭环 + 禁用账号令牌失效），`PrivacyService` 注销 Outbox 持久重试（`USER_DATA_DELETE` 由 outbox-publisher 投递 notify，支持重试/死信），K 线叠加均线与预警横线；新增受控 Kafka 回放脚本 `scripts/ops/replay_kafka_ticks.py`（默认 dry-run、`replay-` 隔离消费组、限速/时间窗/审计）、`kline_reconcile.py` 多周期对账与指标汇总，以及端到端冒烟脚本 `scripts/ops/smoke_e2e.py`。
- **PG V6 迁移**：`migrations/postgres/V6__push_dnd_health_and_admin.sql` 新增 `user_webhook_endpoint.{quiet_hours_json,batch_window_sec,health_status,consecutive_failures,last_error_at}` 与 `user_vip.{quiet_hours_json,daily_push_limit}`，读写查询以 `COALESCE` 兼容未迁移单测库。
- **可观测性与告警**：新增 `quote-push` 队列深度/合并 tick 数/tick 端到端延迟 Histogram，`ws-gateway` 慢消费者丢弃（按套餐/消息类型）/WS 端到端延迟 Histogram/连接拒绝与上限，`notify` 静默跳过/端点降级/异步队列满等指标；看板与 Prometheus 规则同步登记背压、延迟与端点健康告警。
- **发版文档**：本 `[Unreleased]` 收口记录、`docs/product/14-AI选股与Hooks订阅核心演进方案.md` 同步落地状态与待办更新、`docs/ops/observability/observability.md` 登记新指标与告警、`docs/README.md` 更新导航；`make release-check` 迁移/版本/全部文档相对链接 0 错误（暂不修改 `VERSION`）。

### Security（2026-12 深审加固）
- **全栈深审加固**：覆盖 Go 行情/消费/推送链（网关、outbox、ws-gateway、notify、ingest-worker 等）、Java `biz-service` 与 Flink 规则/窗口链路、Python `ai-query`、PC/H5/Admin 前端契约与鉴权边界，修复高危安全漏洞、运行时必现缺陷与并发/重试/排空隐患，并补齐回归测试。
- **供应链门禁**：`scripts/security/verify-pins.sh` 纳管 `deploy/docker/flink.Dockerfile`，全仓 8 个生产 Dockerfile 全部钉不可变 digest；CI/release YAML 与校验脚本保持一致。

### Changed（2026-12 全栈升级与发版收口）
- **发版镜像矩阵**：`.github/workflows/release.yml` 新增 `flink-jobs`（`deploy/docker/flink.Dockerfile`，构建前先在 `services/flink` 执行 `mvn -q -DskipTests package`），不可变镜像矩阵扩展为 14 个，自动纳入 Trivy 扫描、Syft SBOM 与 cosign 签名。
- **文档收口**：`docs/ops/security/supply-chain.md` 同步 8 个生产 Dockerfile 清单与 14 镜像矩阵（清除旧 Gitee Go 残留）；`docs/product/14-AI选股与Hooks订阅核心演进方案.md` §6 相对链接修正至 `../architecture/` 与 `../plans/archive/` 实际目录层级。

### Changed
- **全栈主键统一 UUIDv7（ADR-044）**：PostgreSQL 业务主键与引用列（`migrations/postgres/V1__init.sql` 基线）统一为 `UUID DEFAULT uuidv7()`，标准带横线小写字符串；Proto `RuleMsg.rule_id` / `AlertEvent.rule_id` / `AlertDelivery.user_id`、JWT `uid` claim、WS `ruleId`、Go/Java/Python 服务与 PC/H5/Admin 前端类型同步改为字符串；`alert_cursor_seq` 补拉游标保持 BIGINT。
- **文档同步**：`docs/03` 新增 ADR-044，`docs/04` / `docs/10` / `docs/11` / `docs/12` / `docs/13` 与 `README.md` 更新主键与 JWT claim 口径。
- **架构评审吸收（文档，ADR-047，不改变代码/部署/契约）**：`docs/03` 新增 ADR-047（分层数据/存储职责、事件驱动热路径、OceanBase/StarRocks/Doris 评估触发条件、Aeron/UDP Multicast/SBE/FPGA/RDMA/内存撮合/orderbook 非目标；明确 Kdb+/DolphinDB/StarRocks/OceanBase/Aeron 等当前未采用）；`docs/04` 新增 §9 事件契约/幂等去重/事件时间与到达时间/背压指标/快照与回放原则（区分已实现与待演进）；`docs/09 §3.8` 增加架构演进边界速查表；`docs/13` 文末新增 E1~E9 架构演进待办（replay→Flink/quote-push 脚本、CK-vs-实时 K 线对账、背压/慢消费者指标、事件排序/去重审计、存储分层与 CK 冷归档等）；`docs/14 §6` 记录演进边界与待办；`docs/00` 与 `README.md` 索引/ADR 计数对齐为 47。

### Fixed
- **主链路阻塞与可靠性（二次评审修复）**：
  - `hq-gateway` 批量接入改为整批一次 Kafka `WriteMessages`（`kafkax.PublishProtoBatch`），保留批量失败返回错误语义。
  - `notify` 渠道发送改为有界异步队列 + worker，消费循环不再被慢邮件/SMS/IM/Webhook 阻塞；重复 `delivery_id` 事件跳过外部渠道；`notify_retry` 失败改为原地退避重试并支持 `x-retry-at` 退避消费。
  - `ingest-worker` 改为线程安全批量缓冲：仅写入成功后清空并提交本批全部 offset；CK 延迟重连/健康恢复；Doris 归档补定时/退出 flush 与背压重试。
  - `quote-push` 按分区保存最高 offset 再批量提交；K 线发布失败原地重试不提交 offset；新消费组支持从 latest 启动；多槽位网关按 symbol 哈希分散槽位。
  - `ws-gateway` 告警广播到同一用户全部连接（单连接满队列不阻断其他连接）；槽位租约原子释放、`gwidslots` TTL、单实例槽位上限与 readiness 纳入槽位持有检查；K8s 配置 64 槽候选 + 单实例上限 16。
  - `outbox-publisher` 使用 `FOR UPDATE SKIP LOCKED` 原子认领 `PROCESSING`（60s 崩溃回收），消除 2 副本重复发布。
  - `biz-service` 雷达与套餐定时任务加 Redis 分布式锁；雷达评估并行化并给 ai-query/notify/ClickHouse `RestClient` 加连接/读取超时。
- **Flink 数据正确性与扩展性**：
  - 1m K 线改为基于 `Tick.volume/amount` 累计值的跨窗口差值聚合（`KlineWindowFunction`），修复分钟量额成倍放大；非法/迟到 tick 丢弃。
  - 规则匹配按 symbol 建立二级索引并预解析 condition JSON，规则删除/版本更新清理 `lastTrigger` / `onceFired` / `spikeRef*` 状态。
- **Flink 可观测性**：打包 `flink-metrics-prometheus` 与 log4j2；JM/TM 暴露 9250 指标，Prometheus 增加抓取 job 与 checkpoint/restart/backpressure/busy 告警；Compose Flink 映射 23030/23031 端口。
- **链路追踪（ADR-045）**：`Tick`/`Kline`/`AlertEvent`/`AlertDelivery`/`WsPushMsg` 增加 `trace_id`；Flink 读取 Kafka headers（`x-trace-id`/`traceparent`）注入 proto 与 MDC，JSON 日志输出 `trace_id`，sink 写回 headers；Go 消费侧兼容大小写与 traceparent 并支持 proto 兜底。
- **通知渠道重试与幂等**：渠道发送失败进行 3 次指数退避重试（未配置通道不重试），新增 `notify_channel_retries_total` 指标；重复 `delivery_id` 不再触发外部渠道；`kafkax.Writer` 启用 `acks=all` + Snappy 压缩 + 批量参数。
- **Kafka 消费 lag 监控**：Compose 增加 `kafka-exporter`（23033→9308）与 Kafka INTERNAL 监听，K8s 增加 `kafka-exporter` Deployment/Service，Prometheus 增加抓取 job 与消费 lag/副本不足/离线分区告警组。
- **ws-gateway 消费侧 fencing（ADR-046）**：`SlotConsumer` 增加租约归属校验（每秒最多一次读取 Redis `gwslease:{slot}` 校验 `gateway_id` + `fencing_token`），旧实例消息丢弃并计入 stale 指标；`WsPushMsg` 契约保持冻结不加 token 字段。
- **W3C traceparent 与 OTel Collector/Tempo 接线**：Go `obs` / Java `TraceFilter` / Python `ai-query` HTTP 入口兼容 `traceparent` 并在响应与 Kafka 头同时写 `X-Trace-Id`+`traceparent`；新增 `observability/otel-collector`、`observability/tempo` 配置、Compose/K8s 清单与 Grafana Tempo 数据源。
- **生产配置固化**：`kafkax.NewWriter` 回归测试固定 `acks=all`/Snappy/批量参数；`docs/13` 明确游标行锁与 `kafka-go` 无幂等生产者的约束及剩余基础设施项。

### Added（2026-12-19 全量待办波）
- **基础设施/备份**：`scripts/backup/backup.sh` 支持 full/pg_basebackup + SHA256SUMS/manifest + S3/保留/失败 webhook；`scripts/restore/restore.sh` 恢复演练；`30-jobs/backup.yaml`（CNPG ScheduledBackup + backup-logical CronJob）、`migrate-job.yaml`；`operators-cr` barmanObjectStore/Flink HA/S3 Secret；`infra/terraform` VPC/DNS/RDS/S3 骨架；`40-stateful/pgbouncer.yaml` 接入；`docs/ops/backup-restore.md` 等。
- **TLS/状态页/网关加固**：`50-edge/cert-manager.yaml`（ClusterIssuer/Certificate/ApisixTls）、`deploy/status-page` + maintenance 路由/开关；APISIX upstream 健康检查/超时/重试、Redis 共享 `limit-count`、`/api/v1/ai/*` 可信 `X-User-Id` 注入、匿名 `/api/v1/rum` 路由。
- **迁移/CI/CD/供应链**：`scripts/migrate/apply.sh` 数值排序/事务/advisory lock/checksum/drift 预检 + `verify_migrations.py` 校验 PG/CK/Doris；`.gitee/workflows/{ci,cd}.yml` + `.github/workflows` 更新；基础镜像 digest pin（含工具镜像）；`scripts/security/{verify-pins,scan,sbom}.sh`；13 镜像矩阵含 `rum-collector`；staging/prod overlay 不可变 tag/补丁与安全上下文/LimitRange/成本标签；Chaos Mesh 清单与压测脚本/HPA values。
- **可观测性**：Loki+Alloy（Compose/K8s/14d 保留/Grafana datasource）；完整告警（APISIX SLI/磁盘/证书/备份/CNPG/配额/RUM/拨测/熔断）；Grafana 口令 external Secret/env fail-fast；blackbox 外网拨测；`services/rum-collector` + PC/H5 RUM 埋点；on-call/stop-loss/postmortem 文档。
- **运行时韧性/安全**：`packages/resilience`（熔断/超时/Prometheus）、`packages/featureflags`（百分比/用户哈希灰度）、ws-gateway 连接上限/服务端 ping/SIGTERM 摘流、ai-query JSON 日志 + OTel span/span link + trusted-proxy XFF + 每用户 LLM 配额、Go 6 服务 OTel SDK/OTLP + HTTP/Kafka span、notify PII 脱敏/终态清理/安全非零额度/user-data 内部端点、biz-service JSON 日志 + `micrometer-registry-prometheus`、PG V3 索引与 Doris V2 90d TTL、JWT kid 密钥环/双内部令牌/账号锁定/refresh 轮换/RBAC/captcha/限频/账号导出删除/明文 secret 回填端点。
- **文档**：`docs/04` 补充 Tick 累计量额与 1m K 线差值口径；`docs/13` 更新已修复项与仍存缺口。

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

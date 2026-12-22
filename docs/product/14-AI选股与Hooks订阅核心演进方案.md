# 14 - AI 选股与 Hooks 订阅核心演进方案（产品聚焦 + 历史规划收口）

> **日期**：2026-12-15（基于 `master` `7f5b49d` 代码与 `docs/12`、`docs/13` 全量盘点；2026-12 产品跃迁波已同步 Phase 4 落地状态与 §6.3 待办更新）
> **产品定位**：以 **AIQuery（分析与选股）** + **Hooks 订阅（实时监听与自动化推送）** 为双核心，**不做交易**。
> **文档分工**：本文承载项目聚焦后的产品体验演进路线、数据宽表架构、Hooks 平台设计以及历史未完成规划的统一收口；底层冻结契约与验收口径仍以 `docs/04`、`docs/07`、`docs/11` 为准，生产安全与稳定性缺口追踪仍在 `docs/13`。

---

## 1. 产品聚焦与边界

### 1.1 双核心定位

| 核心模块 | 对标体验 | 解决的用户问题 | 核心交付物 |
|---|---|---|---|
| **AIQuery（分析与选股）** | 同花顺问财 / 东方财富妙想 / TradingView Screener | 用自然语言或多轮对话快速筛选标的、通过积木条件精细微调、查看客观盘面统计与命中依据 | NL2DSL 解析、多维度选股宽表、条件编排器、多轮追问、盘面客观归纳 |
| **Hooks 订阅（监听与推送）** | TradingView Alert Webhook / GitHub Webhooks / 盯盘雷达 | 把选股条件或个股监控转化为 7×24 自动化监听，触发即通过 Webhook / 飞书 / 钉钉 / 企微 / 邮件 / WS 推送 | 标的级 Hook（Flink 实时）、策略级 Hook（动态选股池雷达）、多端点模板、Test Ping、投递日志与重放 |

### 1.2 明确边界（不做清单）

- **不做实盘交易、下单接口、撮合、资金托管或券商账户代管**；
- **不做投资建议、收益预测或“买卖点推荐”**；AI 解释与盘面归纳仅基于真实查询数据做客观统计汇总，附免责声明；
- **商业化保持设计交付口径**（不接真实支付收款），套餐配额与计量作为技术闭环与风控防线。

---

## 2. 现状代码诊断（截至 `7f5b49d`）

现有工程骨架已具备多源行情接入、Kafka + Flink 规则匹配、白名单参数化查询、few-shot 飞轮和 PC/H5 双端编排器，但按“接近大厂选股 + 开发者级 Hooks”标准复核源码，存在 5 处关键体验断层：

1. **选股维度窄且结果信息缺失**：
   - `ai-query/app/application/nl2cond.py` 与 `ai-query/app/infrastructure/clickhouse.py` 仅覆盖价格、涨跌幅、成交量、成交额 4 个实时快照维度，缺标的元数据（名称、行业、概念、板块、是否 ST、市值、PE/PB）与技术指标/形态（均线、MACD、RSI、量比、换手率、N 日新高、连涨天数）。
   - `clickhouse.py` 已实现 `_hit_reason()` 但 `screen()` 未返回；结果排序写死 `ORDER BY last_price DESC`（置顶恒为高价股）；且 `SELECT ... FROM tick_local GROUP BY symbol` 无时间窗口过滤，历史数据累积后有全表扫风险。
   - PC/H5 结果表未展示股票名称、所属行业、成交额和命中原因。
2. **前后端交互断层与双次查库**：
   - 后端 `42824bc` 新增了 `UnknownResult`（`explain`/`off_topic`/`unsupported`），但前端 `apps/pc-web/src/features/screener/ui/screener-page.tsx` 未处理 `explain`，将其直接塞入 `ConditionBuilder` 并触发 `validateCondition` 报「未知条件类型: UNKNOWN」。
   - 前端 AI 生成先调 `/api/v1/ai/query`（已查一次 CK），回调又触发 `/api/v1/ai/screen`（重复查第二次 CK）。
3. **“选股 → 订阅监听”闭环断裂**：
   - 组合条件（`all`/`any`）选股后，前端禁用订阅按钮；`RuleConditionValidator.java` 与 Flink `RuleConditions.java` 不支持组合条件，且未同步支持 `VOLUME_BELOW`、`PCT_RANGE`、`AMOUNT_ABOVE`。
   - 目前仅支持“针对单只股票创建规则”，尚不支持“订阅整套选股策略本身（全市场动态池有新票命中即触发 Hook）”。
4. **单轮无状态交互，缺多轮对话追问**：无法连续迭代（如“去掉 ST 和科创板” → “按成交额排前 20” → “总结板块分布”）。
5. **Hooks 体验停留在底层适配器，未产品化**：
   - APISIX 网关（`deploy/apisix/apisix.yaml` 与 `deploy/k8s/50-edge/apisix-routes.yaml`）缺 `/open/v1/*` 与 `/internal/hooks/*` 路由，同时 `/api/v1/admin/*` 仍暴露在公网 `/api/*` 下（`docs/13` P0-1）。
   - `SubscribeService.java` 的 `channelPrefer` 未开放 `dd`/`feishu`/`webhook`；`OpenApiController.java` 订阅接口仅支持涨跌幅；缺少 Test Ping、多端点管理、自定义 Payload 模板与投递回放。

---

## 3. 数据库与 OLAP 演进策略（CK vs Doris / StarRocks）

结合新定位重新评估存储层（对齐 ADR-002 / ADR-016）：

- **关键事实**：盘中实时选股查的是 **全市场 ~5,300 只标的的当前宽表**（约 5,300 行）和 **近 1~2 年日频指标宽表**（百万行级），**不应在选股查询中全表扫描数十亿行原始 tick**。
- **阶段策略**：
  1. **Phase 1 ~ Phase 2（保留 ClickHouse 单 OLAP，不切换）**：
     - 现有 `ingest-worker`、`KlineService`、`ai-query`、回填与对账脚本均已围绕 ClickHouse 稳定运行，零迁移成本、单机内存占用最低。
     - 通过「时间窗口裁剪 + `stock_snapshot_latest` 最新快照表 + `stock_daily_indicator` 日频指标宽表 + `symbol_meta` 维表补全」，即可稳定实现 **10~50ms** 选股响应。
  2. **Phase 3+ 升级逃生门（StarRocks / Apache Doris 3.x，二选一）**：
     - 仅当数据模型扩展到 6+ 张独立维度表（实时快照、日线指标、财务报表、板块概念、主力资金流、公告舆情、历史告警）且需要 **高频 Primary Key 实时 Upsert + AI 生成复杂多表 Join**，或现有 CK + 可选 Doris 双集群维护成本/查询 P99 不达标时，先做 POC 对比，再按 ADR-016/ADR-047 **在 StarRocks 与 Apache Doris 3.x 中只选一个**并新增 ADR；优先单 OLAP 替代而非长期维护「CK + Doris 外表映射」或 CK+Doris+StarRocks 多集群。
     - **当前状态**：维持 ClickHouse 单 OLAP 为主；Doris 仅为可选归档/分析（默认关闭）；StarRocks 未采用。OceanBase/Kdb+/DolphinDB/Aeron/UDP Multicast 等边界见 §6 与 ADR-047。

---

## 4. 三阶段核心演进路线

### Phase 1：体验闭环打通 + P0-1 安全收口（✅ 已完成并全栈验收通过，2026-12-15）

> 目标：修通「自然语言/积木选股 → 结果可排序/有名称与命中原因 → 全条件与组合条件一键订阅 → Hooks 通道可达与 Test Ping」，同步清零网关 P0-1 暴露问题。

| 编号 | 模块 | 交付内容 | 验收标准 |
|---|---|---|---|
| **P1-1** | `ai-query` | ① 新增 `POST /api/v1/ai/parse`（仅解析条件不查 CK，消除双查）；② `/ai/query`、`/ai/screen` 支持 `market` 与 `sort_by`（`pct_desc`/`pct_asc`/`amount_desc`/`volume_desc`/`last_desc`/`last_asc`，默认 `pct_desc`）；③ `clickhouse.py` 增加时间窗口分区裁剪（默认近 7 天），返回 `hit_reason`，并按 `symbol_meta`（PostgreSQL 可降级）回填 `name` 与 `industry`；④ FastAPI 422 校验错误统一收口为 `{code:40001,msg,data}` 信封（销 `docs/12` 尾项）；⑤ `HQ_PROFILE=prod` 下关闭 `/docs` `/redoc` `/openapi.json` | `pytest` 全绿；覆盖 `parse`、`sort_by`、`hit_reason`、422 信封与 prod 关闭 docs |
| **P1-2** | `biz-service` / `flink` / `shared` | 在不修改冻结 Protobuf `RuleType` 枚举的前提下，基于 `RuleType.INDICATOR` 扩展规则校验与 Flink 实时匹配：① `VOLUME` 支持 `>` 与 `<`；② `AMOUNT` 支持 `>`；③ `PCT_RANGE`（`low_pct`/`high_pct`/`direction`）；④ `COMPOSITE`（`all`/`any` 组合树，最大深度 2、单组 ≤10 项，递归匹配所有实时叶子）。同步更新 `tests/fixtures/conditions.v2.json` 单一事实源 | JUnit（biz-service + flink）、pytest、vitest 共享 fixture 全部通过 |
| **P1-3** | `pc-web` / `h5` / `api-client` | ① `ScreenerPage` 支持渲染 `UnknownResult`（`explain`/`unsupported`/`off_topic` 提示卡片）；② AI 生成改走 `aiParse` + 单次 `aiScreen`；③ 新增排序选择器；④ 结果表补齐 **股票名称、成交额、命中原因**；⑤ `conditionToRuleInput` 与 `describeCondition` 支持全部 8 种条件及组合条件，解除订阅按钮禁用 | `biome ci`、`tsc --noEmit`、`vitest` 全绿 |
| **P1-4** | `notify` / `biz-service` / `APISIX` / `K8s` | ① `SubscribeService` 放开 `channelPrefer` 支持 `dd`/`feishu`/`webhook`（校验绑定态）；② `OpenApiController` 订阅接口支持结构化 `ruleType` + `condition`（向下兼容旧 `riseThreshold`/`fallThreshold`）；③ `notify` 新增 `POST /internal/v1/hooks/test`（SSRF 校验 + 禁用 HTTP 自动重定向，返回对端状态码与耗时），`DeveloperController` 新增 `POST /api/v1/developer/config/test`；④ APISIX（compose + K8s）补 `/open/v1/*` 与 `/internal/hooks/*` 路由，并显式 **403 阻断公网 `/api/v1/admin/*`**；⑤ K8s 部署清单补齐 `HQ_INTERNAL_TOKEN` Secret 注入与 `HQ_PROFILE=prod`（销 `docs/13` P0-1） | Go `test`/`vet` 绿；Java 单测绿；网关配置校验无冲突 |

### Phase 2：追平大厂选股核心体验（✅ 已完成并全栈验收通过，2026-12-15）

> 目标：从“实时快照筛股”升级为“多维指标/板块/形态选股 + 多轮对话分析 + 全市场策略监听”。

| 编号 | 模块 | 交付内容 |
|---|---|---|
| **P2-1** | 数据宽表与同步脚本 | ① 扩展 `symbol_meta` / `symbol_profile`（名称、上市板块、申万行业、核心概念、是否 ST、总市值、流通市值、PE-TTM、PB）；② ClickHouse 新增 `stock_snapshot_latest`（全市场 ~5,300 行最新快照，含换手率、量比、振幅、涨跌停状态）与 `stock_daily_indicator`（收盘计算 MA5/10/20/60、多头排列、MACD、RSI、KDJ、20/60 日新高、连涨天数）；③ 收口 `docs/12` 遗留的 T1 收盘聚合任务 |
| **P2-2** | AIQuery v3 对话式选股 | ① Query DSL v3：在现有条件树基础上增加 `exclude_st`、`boards`（主板/创业板/科创板/北交所）、`industries`/`concepts`、`indicators`（技术指标条件）、`sort_by`、`limit`；② 多轮上下文追问（基于上一轮 DSL 增量修改，如“去掉 ST 和科创板”“只看成交额前 15”）；③ 客观盘面总结（基于筛选结果的真实统计做 3~5 条摘要，不编造个股预测） |
| **P2-3** | 策略雷达（Strategy Radar Hook） | ① 新增 `strategy_radar`（用户保存选股条件 DSL + 扫描频率 + 绑定 Hook 渠道 + 冷却/静默时段）；② 盘中每 5~10 秒（或收盘）扫描全市场宽表，维护上次命中集合 `radar:hits:{id}`，**仅在标的首次入池 / 离池时**推送 Hook 事件（`eventType=radar_enter` / `radar_exit`，附带入池快照与命中原因） |
| **P2-4** | 前端工作台升级 | PC 端选股页升级为“对话追问 + 条件积木双联动 + 一键保存为策略雷达”；结果页支持查看命中详情、板块分布小统计、直接加入自选或跳转 K 线 |

### Phase 3：Hooks 开发者平台化与自动化生态（✅ 核心能力已完成并全栈验收通过，2026-12-15）

> 目标：打造对标 TradingView / GitHub Webhooks 的独立监听订阅中心。

| 编号 | 模块 | 交付内容 |
|---|---|---|
| **P3-1** | 多 Hook 端点管理 | 将单用户单条 `api_developer_config.hook_url` 演进为 `user_webhook_endpoint` 多端点模型（支持飞书卡片 / 钉钉 Markdown / 企业微信 / 通用 HMAC Webhook），规则与策略雷达可按条绑定多个端点 |
| **P3-2** | Payload 模板与防轰炸 | 支持变量模板渲染（`{{symbol}}`、`{{name}}`、`{{price}}`、`{{pct}}`、`{{hit_reason}}`）、交易时段门控（`session`）、单次触发自动停用（`once` 闭环）、短窗口批量合并推送（如 10s 内多票入池合并为一条汇总卡片） |
| **P3-3** | 投递可观测与回放 | 前端 Hooks 管理页提供：近 50 条投递记录（Payload、HTTP 状态码、对端响应摘要、耗时、签名头）、一键重放失败投递、开发者 WS 事件报文统一规范、死信队列重放工具 |

---

### Phase 4：双核产品跃迁与全栈协同收口（✅ 已落地，2026-12）

> 目标：AIQuery 从可用到 95 分体验，Hooks 订阅补齐 DND/聚合/端点健康与运维闭环，并清零上一轮遗留。

| 方向 | 已落地状态（2026-12） |
|---|---|
| **AIQuery 条件与排序** | 条件白名单由 14 类扩展至 **20 类**（新增 `ABOVE_MA`/`VOL_RATIO_ABOVE`/`AMPLITUDE_ABOVE`/`CONSEC_DOWN`/`MACD_DEATH`/`LIMIT_UP`），全部走固定 SQL 片段 + 参数占位；排序选项扩展至 **16 种**（6 基础行情排序 + 10 扩展：振幅/量比/RSI 与 PE/市值/换手/主力净流入/ROE 等基本面排序）；结果透出全量基本面与指标列并保留 `hit_reason` |
| **频次预览与多轮对话** | 新增 `POST /api/v1/ai/preview-frequency`（`{condition, filters?, market?, days?}` → `{days, avg_daily, max_daily, min_daily, recent:[{date,hits}], note?}`，实时条件附日频近似提示）；`/api/v1/ai/chat` 支持基于上一轮条件/过滤/排序的结果感知增量追问与客观盘面总结（不输出买卖点/投资建议） |
| **PC/H5 工作台** | PC 端落地 `ScreenFilters` 可视化面板、动态指标列、CSV 导出（BOM/转义/防公式注入）、8 套精选模板、气泡对话撤回与单次直查；H5 同步多轮对话/过滤器/微盘摘要；两线共享 `@hq/web-core` `watchlistStore`；WS 客户端接入 `sub_ack` 与 RTT `ping`/`pong` 帧 |
| **Hooks 推送引擎** | `notify` 支持用户级/端点级静默时段 DND（`quiet_hours_json` 冻结形态，跨午夜/时区）、`batch_window_sec` 短窗口聚合合并（默认 0=关闭，10s 仅为前端可选档位；50 条上限与停机 Drain 零丢弃）、端点健康度（连续失败 ≥10 → `degraded` + `last_error_at`，成功自动恢复 `healthy`）；`biz-service` 提供规则 dry-run/批量启停、端点模板实时预览与 V6 字段读写（`COALESCE` 兼容）；`ws-gateway` 权益缓存失效走 `/internal/v1/entitlement/{uid}` 回源兜底 |
| **遗留清零** | 管理端用户治理（搜索/过滤/分页/禁用启用闭环与令牌失效）、`PrivacyService` 注销 Outbox 持久重试（`USER_DATA_DELETE` → outbox-publisher → notify，重试/死信）、策略雷达 `exit` 失败保底重试、K 线叠加均线与预警横线 |
| **运维与观测** | 受控 Kafka 回放脚本 `scripts/ops/replay_kafka_ticks.py`（默认 dry-run、消费组强制 `replay-` 隔离、时间窗/限速/审计）、`kline_reconcile.py` 多周期对账（1m/5m/15m/60m/1d）、`compute_daily_indicators.py --rollup-kline` 与指标汇总、端到端冒烟脚本 `scripts/ops/smoke_e2e.py`；`quote-push`/`ws-gateway`/`notify` 背压队列深度、慢消费者丢弃、tick/WS 端到端延迟 Histogram 与端点降级指标已接入观测手册 |

## 5. 历史未完成规划统一盘点与整合排期（收口 `docs/12` + `docs/13`）

将此前分散在 `docs/12` 和 `docs/13` 中的全部未完成项统一归口，避免双轨失同步：

### 5.1 `docs/13` 生产就绪 P0 项状态与排期

| 编号 | 原 `docs/13` P0 项 | 当前真实状态（2026-12-15 核验） | 处置与归属 |
|---|---|---|---|
| **P0-1** | 运维接口 `/api/v1/admin/*` 公网暴露 + K8s 缺 `HQ_INTERNAL_TOKEN` / `HQ_PROFILE=prod` | ✅ **已于 2026-12-15 Phase 1（P1-4）修复** | APISIX 403 阻断 + K8s `HQ_PROFILE=prod` + Secret 注入 |
| **P0-2** | 密码哈希固定盐 SHA-256 | ✅ **已于 12-01 `4edcd50` 修复**（BCrypt cost=12 + 旧哈希登录自动 rehash） | 同步回写 `docs/13` 销项 |
| **P0-3** | 网络隔离（K8s NetworkPolicy、compose 暴露、Webhook SSRF 重定向/DNS 重绑定） | ✅ **仓库侧已收口（2026-12-15）**：compose 收敛 `127.0.0.1`、Webhook/IM 禁重定向、K8s `network-policies.yaml` 屏蔽私网与云元数据 | 云侧固定出口 IP 与 CNI 实测留作上线集群核验 |
| **P0-4** | 告警链路断（Alertmanager 占位地址、3 服务缺采集、无日志采集） | ✅ **仓库侧已收口（2026-12-19 全量待办波）**：全服务指标/探针 + Loki/Alloy 日志采集 + 完整告警（APISIX SLI/磁盘/证书/备份/Kafka lag/Flink/RUM/拨测）+ biz-service Prometheus 依赖 | 生产 Alertmanager Webhook URL 与真实集群观测栈验证（外部注入） |
| **P0-5** | 备份仅手动本机，缺定时/异地/PITR/恢复演练 | ✅ **仓库侧已收口（2026-12-19 全量待办波）**：`backup.sh` full/basebackup/S3/保留/失败 webhook + `restore.sh` 演练 + CNPG `ScheduledBackup`/CronJob + `barmanObjectStore` + docs/ops/backup-restore.md | 真实对象存储凭据、PITR 与恢复演练上集群执行（外部） |
| **P0-6** | 无 CD、无 staging/prod overlay、镜像固定 `0.1.0`、Gitee 无流水线 | ✅ **仓库侧已收口（2026-12-19 全量待办波）**：Gitee `.gitee/workflows/{ci,cd}.yml`、GitHub CI/release、13 镜像矩阵（Trivy/SBOM/cosign）、staging/prod overlay 不可变 tag/审批门、CD 复制层级修复 | 真实 Gitee Go Runner/Secrets/KUBECONFIG/审批与发布演练（外部） |
| **P0-7** | 附录 1~4 数据正确性缺陷（outbox 死信、notify 重投丢消息、主键撞键、配额并发） | ✅ **已于 12-01 `4edcd50` 全部修复**（含附录 5~6 与 Token 吊销；附录 7 于 `7f5b49d` 修复） | 已清零 |
| **P0-8** | Spring Boot 3.4.2 EOL + 中间件镜像升级 | ✅ **已升级（`5ca0357` + ADR-043）**：Spring Boot `3.5.16` LTS、Go `1.27.4`、OLTP 全量迁移 **PostgreSQL 18**、缓存升级 **Redis 8** | 已清零 |
| **P0-9** | TLS 自动签发监控 + 状态页/维护页 | ✅ **仓库侧已收口（2026-12-19 全量待办波）**：cert-manager ClusterIssuer/Certificate/ApisixTls、状态页/维护页 + maintenance ConfigMap/route/toggle、证书到期与备份失败告警 | 真实域名 DNS/ACME 签发与集群实测（外部） |

### 5.2 `docs/12` 历史功能尾项与环境验证项归口

| 历史登记项（来源 `docs/12 §0`） | 处置与归属 |
|---|---|
| Python 422 校验错误信封 | ✅ **已于 2026-12-15 Phase 1（P1-1）收口**（`RequestValidationError` → HTTP 400 + `{code:40001,msg}`） |
| T1 日频评估收尾（收盘聚合 + 指标评估） | ✅ **已于 2026-12-15 Phase 2（P2-1）收口**（`compute_daily_indicators.py` 1m 收盘聚合 + 指标宽表 `V3__screener_wide_tables.sql`） |
| `once` 闭环 / 交易时段 `session` 生效 / 涨停 ST 档（5%） | ✅ **`once`/`session`/`expire_at` 已在 Flink `RuleMatchFunction` 与策略雷达落地（2026-12-15）**；ST 识别已入 `symbol_meta.is_st` |
| per-user LLM 日配额（替代按伪造风险的 XFF IP 限额） | ✅ **已落地（2026-12-19）**：APISIX jwt-auth 后注入可信 `X-User-Id`（剥离伪造头），ai-query 仅信任 trusted proxy + `LLM_DAILY_PER_USER=100`，key `llm:quota:user:{uid}:{date}`；无 uid 时回退每 IP/全局配额（`docs/ops/llm-quota-uid.md`） |
| WS 非法帧错误提示帧 & 开发者 WS 事件报文规范 | ✅ **WS 错误帧 `{type:"error", data:{code,msg}}` 已在 `ws-gateway` 落地（2026-12-15）** |
| 死信队列重放工具 | ✅ **已落地（2026-12-15）**：`scripts/ops/replay_dlq.py`（outbox 死信重放）+ PC 端投递日志单条重放 |
| `benchmark-small/large` 集群压测、K8s Operator CR 集群实测、深历史回填、真实商用短信验证 | **保留在 U3 集群验收队列**（依赖多节点集群与外部凭据） |
| MiniQMT 源、真实支付对接、Doris 过早启用 | **维持暂缓 / 不做**（符合当前“不做交易、CK 单 OLAP 优先”定位） |

### 5.3 2026-12-19 全量待办波收口与剩余外部项

五路分支（infra / ci / obs / bizsec / runtime）已集成至 master 并通过独立校验，覆盖：备份/PITR 清单与恢复脚本、cert-manager + 状态页/维护页、APISIX 健康检查/超时/重试/Redis 共享限流/可信 `X-User-Id`/RUM 路由、迁移加固与 K8s Job、Terraform/S3/Flink HA/PgBouncer、Gitee CI/CD + 供应链（digest pin/Trivy/SBOM/cosign）、工作负载安全上下文/LimitRange/成本标签/Chaos/负载/HPA、Loki+Alloy 日志、完整告警与 Grafana 外部口令、blackbox 外网拨测、RUM 采集服务与 PC/H5 埋点、值班/止损/复盘文档、认证锁定/refresh 轮换/RBAC/密钥轮换/captcha/限频/PII 导出删除/保留期清理/JSON 日志、共享熔断/超时/特性开关/ws-gateway 连接上限与摘流/ai-query+Go OTel Span/可信 XFF/每用户 LLM 配额、对象数据内部导出删除与 notify 安全额度/PII 脱敏。

**剩余仅外部/云侧验证**（详见 `docs/13` 文末）：真实 AWS/Terraform/CNPG/PgBouncer/Strimzi/Flink CR apply、真实域名 ACME/cert-manager、真实对象存储/PITR/恢复演练、Gitee Runner/Secrets/审批与发布演练、真实多地域拨测/RUM 域名、生产 Alertmanager 接收渠道、真实 Flink/kafka-exporter/cert-manager/CNPG 指标名核对、真实短信/邮件/LLM/行情源凭据、节点 nofile/sysctl 下发、真实 Chaos/压测执行、手机号/邮箱静态加密与外部密钥管理、Java OTel Agent 完整 Span、云账单/Kubecost 成本指标。

---

## 6. 架构演进边界与后续待办（ADR-047 评审吸收，2026-12-19）

> 详细决策/理由见 [ADR-047](../architecture/03-架构决策记录-ADR.md)，生产就绪侧待办表见 [docs/13 架构演进待办](../plans/archive/13-生产就绪清单.md)，事件契约/回放/去重细节见 [docs/04 §9](../architecture/04-数据模型与接口契约.md)，选型速查见 [docs/09 §3.8](../plans/archive/09-最终规划与技术选型.md)。以下均为**演进原则与待办（backlog）**，不计入 Phase 1~3 已完成范围，也不代表已实现。

### 6.1 现状与未采用清单（边界）

| 方向 | 当前状态（仓库事实） | 边界说明 |
|---|---|---|
| 分层存储 | PostgreSQL 18（OLTP/Outbox）、ClickHouse（tick/K线/宽表）、Redis 8（热状态）、Kafka（事件日志，3d/1h/7d）、S3（Flink checkpoint/savepoint + 备份上传，**仓库侧已配置，真实云凭据/集群验证待外部**）；Doris 仅可选归档（默认关闭） | 不把 tick 塞 PG、不把 Redis/事件日志当历史库；CK 冷归档 S3 仍为设计目标（`tick_local` TTL 12m 已落地，`kline_local` 无 TTL，冷归档待演进） |
| 事件驱动热路径 | `行情源→hq-gateway→Kafka→Flink/quote-push/ingest-worker→alert_event/ws_push→notify/ws-gateway` **已是现行主链路**；Debezium 仅 U2 可选对账（当前未默认部署） | 不使用 DB/CDC 驱动行情/告警热路径；不引入 Flume 作为主链路（未采用） |
| OceanBase / Oracle | **未采用**（OLTP 保持 PostgreSQL 18，ADR-043） | 仅真实多地域强一致金融账本/清算需求才评估 OceanBase；Oracle 商业授权/多库兼容不引入 |
| StarRocks / Doris / Kdb+ / DolphinDB | StarRocks、Kdb+、DolphinDB **未采用**；Doris 仅可选归档默认关闭；主 OLAP 为 ClickHouse | StarRocks/Doris 复杂多表实时数仓需求成立时二选一；Kdb+/DolphinDB 不引入第二套时序/内存列存栈 |
| 内存撮合 / 订单簿（orderbook） | **非目标、未实现** | 项目不做交易/下单/撮合/资金托管（§1.2），不实现 L2/逐笔委托簿 |
| Aeron / UDP Multicast / SBE / FPGA / RDMA | **未采用、未预埋**；内部序列化继续 Protobuf（ADR-011） | 不用于公网/客户端推送与告警可靠投递；仅未来受控内网/同机房低延迟内部扇出且集群 benchmark 触发时评估 Aeron/UDP Multicast |

### 6.2 评估触发条件（评审线，非当前任务）

- **OceanBase**：出现真实多地域强一致金融账本/清算需求（真实交易/资金/清算账本、跨地域多活要求 RPO=0），且容量/故障演练证明 PostgreSQL 18 + CloudNativePG 无法满足 → 单独立项 POC + 新 ADR；否则保持 PG 18。
- **StarRocks / Doris**：出现复杂多表实时数仓/CDC 分析需求（6+ 独立维表、高频 Primary Key 实时 Upsert + AI 复杂多表 Join），或 CK+可选 Doris 双集群维护成本/查询 P99 不达标 → POC 后**只选一个**并通过新 ADR 切换；当前两者均未切换。
- **Aeron / UDP Multicast**：仅在**受控内网/同机房**部署，且集群 benchmark（benchmark-small/large）证明 `Kafka→quote-push→ws_push` 内部分发路径的延迟/吞吐/背压成为瓶颈（无法通过现有水平扩容满足验收线）→ 对比压测 + 组播网络运维/故障域评估 + 新 ADR；永不用于公网/客户端推送。

### 6.3 后续待办（backlog 与已落地状态）

以下条目中 1/2/4 已在 2026-12 产品跃迁波落地，其余仍按触发条件立项；具体触发线/状态以 docs/13 架构演进待办（E1~E9）为准：

1. **受控 replay → Flink / quote-push 脚本**（✅ **已落地 2026-12**：`scripts/ops/replay_kafka_ticks.py`，默认 dry-run 安全审计、消费组强制 `replay-` 隔离、支持 `--topic/--from-ts/--to-ts/--limit/--rate` 与审计摘要；需真实补数时显式 `--apply`）。
2. **CK vs 实时 K 线对账**（✅ **已落地 2026-12**：`scripts/reconcile/kline_reconcile.py --periods 1m,5m,15m,60m,1d` 多周期聚合对账并输出周期摘要/补拉清单；实时链路直接对账仍按需扩展）。
3. **事件路径纪律：Kafka 为主线，避开 DB/CDC 热路径**（触发：新增数据源/下游或架构评审）：新消费方使用独立消费组异步物化；Debezium 只做规则对账；不引入 Flume；不以 CDC 作为第二实时热路径。
4. **背压/慢消费者指标补全**（✅ **已落地 2026-12**：`quote-push` 队列深度 `quote_push_queue_depth`/`quote_push_push_queue_depth`、合并 tick 数、`quote_push_tick_e2e_latency_ms`；`ws-gateway` 慢消费者丢弃 `ws_slow_consumer_drops_total{tier,msg_type}`、`ws_push_e2e_latency_ms`、连接拒绝/上限；`notify` 静默跳过/端点降级/队列满；已登记观测手册与告警）。
5. **事件排序/去重审计**（触发：U3 验收前或出现重复告警/迟到 tick）：审计规则版本覆盖、`delivery_id` 唯一键/客户端去重、CK `ingest_version` 后写覆盖、迟到 tick 丢弃与回填重叠覆盖，补测试/指标/告警。
6. **存储分层纪律与 CK 冷归档**（触发：数据量增长/保留期复核）：保持 PG18/CK/Redis/Kafka/S3 单一职责；实现并验证 CK TTL→S3 冷归档（当前 `tick_local` TTL 12m 已落地，`kline_local` 无 TTL，冷归档 S3 仍为设计目标；S3 现用于 Flink checkpoint/savepoint 与备份）。

> 明确非目标（当前不做、不预埋）：内存撮合/订单簿、公网/客户端 Aeron 或 UDP Multicast、当前引入 SBE/FPGA/RDMA、Oracle、Kdb+、DolphinDB、Flume 主链路。

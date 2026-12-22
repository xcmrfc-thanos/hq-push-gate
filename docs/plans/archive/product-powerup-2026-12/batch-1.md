# Batch 1 任务书（12 路并行 · V6 迁移 / AI 底层 / 脚本 / Go 推送与可观测 / Flink / biz / 前端包与管理台）

> **先读**：[SPEC.md](./SPEC.md) §1（硬红线）。**只读你自己的章节**，严禁修改 `Owned Files` 白名单外的文件！

---

## §P1-01：`p1-migrations-v6`（PG V6：静默时段、端点健康度与推送聚合字段）
- **Owned Files**：`migrations/postgres/V6__push_dnd_health_and_admin.sql`（新建）
- **必改项**：
  1. 新建幂等迁移 `V6__push_dnd_health_and_admin.sql`（`ADD COLUMN IF NOT EXISTS`）：
     - `user_webhook_endpoint` 新增：`quiet_hours_json TEXT`（如 `{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`）、`batch_window_sec INTEGER NOT NULL DEFAULT 0`（>0 开启短窗口合并推送）、`health_status VARCHAR(16) NOT NULL DEFAULT 'healthy'`（`healthy`/`degraded`）、`consecutive_failures INTEGER NOT NULL DEFAULT 0`、`last_error_at TIMESTAMPTZ`；
     - `user_vip` 新增：`quiet_hours_json TEXT`、`daily_push_limit INTEGER NOT NULL DEFAULT 0`（0=不限）；
     - 为 `user_webhook_endpoint(user_id, health_status)` 建轻量索引。
  2. 运行 `python3 scripts/migrate/verify_migrations.py` 验证 PG V1~V6 连续性与校验和全绿。
- **验收**：`python3 scripts/migrate/verify_migrations.py`

---

## §P1-02：`p1-ai-domain-sql`（AIQuery 条件 14→20 类、全指标透出、14 排序与 30 天频次预览）
- **Owned Files**：`services/ai-query/app/domain/**`, `services/ai-query/app/infrastructure/clickhouse.py`, `services/ai-query/app/infrastructure/symbol_repo.py`, `services/ai-query/app/tests/test_p1_ai_domain_sql.py`
- **必改项**：
  1. `app/domain/condition.py`：在零 ClickHouse 迁移前提下复用 `stock_snapshot_latest` / `stock_daily_indicator` 既有列，新增 **6 类高频白名单条件**（总数 14→20）：
     - `ABOVE_MA`（`period: Literal[5, 10, 20, 60] = 20`，站上 N 日均线）；
     - `VOL_RATIO_ABOVE`（`threshold: float > 0 <= 100`，5 日放量倍数）；
     - `AMPLITUDE_ABOVE`（`threshold: float > 0 <= 100`，日内振幅 >= X%）；
     - `CONSEC_DOWN`（`days: int 2..20`，连续下跌 N 天超跌）；
     - `MACD_DEATH`（MACD 死叉 `ind_macd_cross = -1`）；
     - `LIMIT_UP`（涨停，支持可选 `threshold: float = 9.8` 兼容不同板块）。
  2. `app/infrastructure/clickhouse.py`：
     - `build_sql()` / `screen()` 透出 `amplitude` 及日频指标字段（`rsi14`、`vol_ratio_5d`、`consec_up_days`、`consec_down_days`、`ma5`、`ma20`、`ma60`），同时优化非指标查询亦可选按 `amplitude` 筛选；
     - 扩展 `SORT_WHITELIST` 新增 `amplitude_desc`、`vol_ratio_desc`、`rsi_asc`（含指标列时可用）；
     - 新增 `preview_frequency(cond, market="A_SHARE", days=30, allowed_symbols=None) -> dict`：基于 `stock_daily_indicator` 聚合最近 `days` 个交易日每天命中标的数，返回 `{days, avg_daily, max_daily, min_daily, recent: [{date, hits}]}`（全参数化绑定，纯实时价条件平滑给出提示）。
  3. `app/infrastructure/symbol_repo.py`：新增 `sort_rows_by_fundamental(rows, sort_by)` 支持按基本面排序（`pe_asc`、`pe_desc`、`market_cap_desc`、`market_cap_asc`、`turnover_desc`、`main_inflow_desc`、`roe_desc`，缺失值自动沉底），供 Batch 2 `nl2cond.py` 扩展至 14 种排序。
  4. 补齐 `test_p1_ai_domain_sql.py` 全覆盖单测（含 SQL 参数化注入防护校验）。
- **验收**：`python3 -m pytest services/ai-query/app/tests -q`

---

## §P1-03：`p1-scripts-ops`（受控 Kafka 回放脚本 + 多周期 K 线对账 + 日频指标脚本增强）
- **Owned Files**：`scripts/ops/replay_kafka_ticks.py`（新建）, `scripts/reconcile/kline_reconcile.py`, `scripts/daily/compute_daily_indicators.py`, 及对应测试文件
- **必改项**：
  1. **新建 `scripts/ops/replay_kafka_ticks.py`**（落地 ADR-047 待办 #1）：支持 `--topic`（默认 `tick_raw`）、`--target-topic`、`--from-ts` / `--to-ts`、`--group`（强制隔离消费组前缀 `replay-`）、`--rate`（限速 msg/s）、`--limit`、`--dry-run`（默认开启安全模式，不真实生产），输出结构化回放审计摘要；
  2. **增强 `scripts/reconcile/kline_reconcile.py`**（落地 ADR-047 待办 #2）：新增 `--periods 1m,5m,15m,60m,1d` 支持多周期聚合核对与差异汇总 JSON 输出，保持原 CLI 参数 100% 向后兼容；
  3. **增强 `scripts/daily/compute_daily_indicators.py`**：补齐计算耗时/覆盖标的数/缺失告警结构化日志摘要，确保新条件依赖的 `ma5/ma10/ma20/ma60`/`vol_ratio_5d`/`consec_down_days`/`macd_cross` 边界计算精确。
- **验收**：脚本 `--help` 正常退出且 `python3 -m pytest services/ai-query/app/tests -q` 绿灯。

---

## §P1-04：`p1-quote-push-obs`（`quote-push` 背压与端到端延迟指标补齐）
- **Owned Files**：`services/quote-push/**`
- **必改项**（落地 ADR-047 待办 #4）：
  1. 在 `quote-push` 补齐 Prometheus 指标：`quote_push_queue_depth`（Gauge，待刷/待扇出缓冲深度）、`quote_push_tick_e2e_latency_ms`（Histogram，`now_ms - tick.TimestampMs`，覆盖 `[5, 10, 25, 50, 100, 250, 500, 1000, 2000]` 桶）、`quote_push_merged_ticks_total`（Counter，合并省流统计）；
  2. 补齐单测验证指标采样与非负/异常时间戳防护（未来时钟偏移 clamp 为 0）。
- **验收**：`go test -race ./services/quote-push/...`

---

## §P1-05：`p1-ws-gateway-obs`（WS 背压指标、订阅确认帧、RTT 与 VIP 缓存回源兜底）
- **Owned Files**：`services/ws-gateway/**`
- **必改项**：
  1. **补齐 ADR-047 待办 #4 指标**：新增 `ws_slow_consumer_drops_total{tier,msg_type}`（慢消费者队列满丢弃细分计数）与 `ws_push_e2e_latency_ms`（Histogram，测量行情/告警下行延迟）；
  2. **优化客户端实时体验**：`subscribe`/`unsubscribe` 处理成功后向客户端回发轻量确认帧 `{"type":"sub_ack","data":{"action":"subscribe","count":N}}`；响应客户端 `ping` 时在 `pong` 帧原样回显 `client_ts` 供前端计算实时 RTT；
  3. **修复 VIP 缓存驱逐静默降级为 `free`**：当 Redis `user_vip:{uid}` 未命中且配置了可选 `BIZ_ENTITLEMENT_URL` + `HQ_INTERNAL_TOKEN` 时，经受 `resilience.Breaker` 保护的短超时（500ms）HTTP 回源查询真实权益并回填 Redis；未配置或熔断时优雅降级保持既有行为；
  4. 补齐单测。
- **验收**：`go test -race ./services/ws-gateway/...`

---

## §P1-06：`p1-notify-digest-dnd`（静默时段 DND + 10s 聚合合并推送 + 端点健康追踪）
- **Owned Files**：`services/notify/**`
- **必改项**：
  1. **静默时段（Quiet Hours / DND）**：在 `internal/application/dispatcher.go` 支持读取端点/用户级 `quiet_hours_json`（`start`/`end`/`tz`，支持跨午夜如 `22:00-08:00`）；处于静默窗口内时跳过外部打扰渠道（邮件/短信/IM/Webhook），记录 `skipped_quiet_hours` 指标与日志，但站内 `alert-inbox` 与 WS 保持入库；
  2. **短窗口聚合合并推送（Batch Digest）**：新增 `internal/application/digest.go`：当端点配置 `batch_window_sec > 0`（如 10s）时，将窗口内发往同一 `(user_id, endpoint_id)` 的多条告警/雷达命中聚合为 1 条汇总卡片（飞书/钉钉/企微 Markdown 列表 + Webhook `items[]` 数组），窗口到期或达上限（50 条）立即 flush，并在停机 Drain 时强制 flush 零丢弃；
  3. **端点健康度统计与自愈**：外部端点投递成功时清零 `consecutive_failures` 并置 `health_status='healthy'`；连续失败达 10 次时更新 `user_webhook_endpoint` 为 `health_status='degraded'`、`last_error_at=NOW()` 并递增 `notify_endpoint_degraded_total` 指标（无 DB 单测模式自动跳过）；
  4. 补齐 DND 跨午夜、Digest 合并+停机 flush、健康度熔断单测。
- **验收**：`go test -race ./services/notify/...`

---

## §P1-07：`p1-outbox-user-delete`（`outbox-publisher` 持久重试 `USER_DATA_DELETE`，清零遗留 #2）
- **Owned Files**：`services/outbox-publisher/**`
- **必改项**：
  1. 扩展 `outbox-publisher` 识别 `event_type = 'USER_DATA_DELETE'` 的 Outbox 事件：当配置 `HQ_NOTIFY_URL` + `HQ_INTERNAL_TOKEN` 时，调用 `notify` `DELETE /internal/v1/user-data/{userId}`（受熔断与超时保护），成功则 `MarkPublished`，失败则走既有指数退避重试直至成功或进死信，彻底闭环账号注销跨服务一致性（清零上一轮非阻断遗留 #2）；
  2. 保持原 `RULE_UPSERT` / `RULE_DELETE` 逻辑 100% 兼容，补齐单测。
- **验收**：`go test -race ./services/outbox-publisher/...`

---

## §P1-08：`p1-flink-conditions`（Flink 实时支持 `AMPLITUDE_ABOVE` / `LIMIT_UP` + 算子指标）
- **Owned Files**：`services/flink/**`
- **必改项**：
  1. `RuleConditions.java`：在 `RuleType.INDICATOR` 下新增 `AMPLITUDE`（基于 `tick` 价格振幅或高低价计算）与显式 `LIMIT_UP` 涨停判定（复用已有板块涨停幅值，按市场区分 A 股 10%/20%/30%/ST 5%）；
  2. `RuleMatchFunction.java`：注册 Flink Prometheus Gauge/Counter 指标（当前算子活跃规则数、命中总数、过期清理总数），提升实时规则引擎可观测性；
  3. 补齐 JUnit 单测。
- **验收**：`cd services/flink && mvn -q test`

---

## §P1-09：`p1-biz-admin-users`（管理端禁用账号闭环 #1 + 隐私 Outbox 补偿 #2 + 内部权益回源）
- **Owned Files**：
  - `services/biz-service/src/main/java/com/hqpush/biz/application/{AdminService,PrivacyService,TokenService}.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/domain/UserMapper.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/interfaces/AdminController.java`
  - 新建：`services/biz-service/src/main/java/com/hqpush/biz/interfaces/InternalEntitlementController.java`
  - 对应测试：`{AdminServiceTest,PrivacyServiceTest,TokenServiceTest,AdminControllerTest}.java`（及新建单测）
- **必改项**：
  1. **清零遗留 #1（管理端账号治理闭环）**：
     - `UserMapper` 新增分页列表 `listUsers(keyword, status, limit, offset)` 与 `updateStatus(id, status)`；
     - `AdminService` + `AdminController` 新增 `GET /api/v1/admin/users`、`POST /api/v1/admin/users/{id}/disable`（置 `status=0` + 调用 `TokenService.revokeAllForDisabled(id)` 写 `auth:disabled:{uid}` + 记审计日志）与 `POST /api/v1/admin/users/{id}/enable`（置 `status=1` + 删除 `auth:disabled:{uid}` + 记审计日志）；
  2. **清零遗留 #2（账号注销持久补偿）**：`PrivacyService.deleteAccount()` 在本地事务内额外插入一条 `event_type='USER_DATA_DELETE'` 的 `outbox_event`（`ON CONFLICT (event_key) DO NOTHING`），`afterCommit` 同步快速清理 `notify` 成功则直接将对应 Outbox 标为已发布，失败则由 `outbox-publisher` 持久重试；
  3. **内部权益回源接口**：新建 `InternalEntitlementController` 暴露 `GET /internal/v1/entitlement/{uid}`（校验 `InternalTokenService`），供 `ws-gateway` Redis 驱逐时回源查询 `planType`/`expireTime`；
  4. 补齐单测。
- **验收**：`cd services/biz-service && mvn -q test`

---

## §P1-10：`p1-biz-rules-radar`（规则 Dry-Run 试跑 + `RuleConditionValidator` 同步 + 端点 DND/健康/模板预览 + 清零雷达 exit 遗留 #3）
- **Owned Files**：
  - `services/biz-service/src/main/java/com/hqpush/biz/application/{RuleService,RuleConditionValidator,StrategyRadarService,WebhookEndpointService}.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/application/radar/**`
  - `services/biz-service/src/main/java/com/hqpush/biz/domain/{WebhookEndpoint,WebhookEndpointMapper,StrategyRadarMapper}.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/interfaces/{RulesController,WebhookEndpointController,RadarController}.java`
  - 对应测试：`{RuleServiceTest,RuleConditionValidatorTest,StrategyRadarServiceTest,WebhookEndpointServiceTest}.java`（及新建单测）
- **必改项**（严格对齐 `SPEC.md` §1.5 跨切片冻结契约）：
  1. **同步 `RuleConditionValidator` 支持 `AMPLITUDE` / `LIMIT_UP`**：在 `RuleType.INDICATOR` 白名单补充 `AMPLITUDE`（`op=">"` 且 `0 < value <= 100`）与 `LIMIT_UP`（与 Batch 1 Flink `p1-flink-conditions` 与 Batch 2 `conditions.v2.json` 完全一致，防 `RuleConditionValidatorTest` 失败）；
  2. **规则 Dry-Run 试跑与批量操作**：
     - `RuleService` 注入 `QuoteService` 时**务必在完整构造函数标 `@Autowired` 并保留原有构造函数重载（`quoteService = null` 兜底）**，防止破坏既有单测实例化；
     - `RuleService` + `RulesController` 新增 `POST /api/v1/rules/dry-run`：输入 `{market, symbol, ruleType, condition}`，读取当前 Redis 快照即时评估是否命中，返回 `{matched, currentPrice, currentPct, currentVolume, currentAmount, reason}`；
     - 新增 `POST /api/v1/rules/batch-status`（按 `ids[]` 与 `status: 0|1` 批量启停，同一事务写 Outbox，单次上限 50 条）；
  3. **清零遗留 #3（策略雷达 `exit` 失败保底重试）**：在 `StrategyRadarService` 中，当本轮 `radar_enter` 成功而 `radar_exit` 全部失败时，将 `last_hits_json` 更新为 `(prevHits ∪ enteredHits)`（仅推进已送达的入池集，保留未送达的离池标的供下一轮继续检测推送）；
  4. **端点 DND、聚合窗口、健康度与模板实时预览**：
     - `WebhookEndpoint` / `WebhookEndpointMapper` / `WebhookEndpointService` 读写 V6 字段（查询使用 `COALESCE` 防未迁移单测库空值）；端点 Test Ping 成功时自动重置 `healthStatus='healthy'`、`consecutiveFailures=0`；
     - 新增 `POST /api/v1/hooks/endpoints/preview-template`（基于内置模拟行情渲染 `{{symbol}}`/`{{name}}`/`{{price}}`/`{{pct}}`/`{{hit_reason}}`/`{{event_type}}`，纯内存无外网请求）；
  5. 补齐单测。
- **验收**：`cd services/biz-service && mvn -q test`

---

## §P1-11：`p1-web-pkgs-v3`（前端共享包：20 条件、8 套策略模板、CSV、模板预览与全量新 API）
- **Owned Files**：`web/packages/**`
- **必改项**：
  1. `web/packages/shared/src/`：
     - 补充 6 个新条件（`ABOVE_MA`、`VOL_RATIO_ABOVE`、`AMPLITUDE_ABOVE`、`CONSEC_DOWN`、`MACD_DEATH`、`LIMIT_UP`）的中文描述与校验支持；
     - 扩展 `AIScreenSymbol` 类型含基本面与指标字段（`pe_ttm`、`pb`、`market_cap`、`turnover_rate`、`volume_ratio`、`main_net_inflow`、`main_inflow_pct`、`roe`、`rsi14`、`vol_ratio_5d`、`consec_up_days`、`amplitude`）；
     - 新增 `SCREENER_TEMPLATES`（8 套分类精选选股模板：趋势多头放量、超跌 RSI 企稳、低估值高 ROE 蓝筹、主力资金异动、连涨创 20 日新高、均线多头+MACD 金叉、放量突破 20 日均线、涨停强势股）；
     - 新增纯函数 `rowsToCsv(rows, columns)`（含 BOM 兼容 Excel、防 CSV 公式注入转义 `=+-@`）与 `renderHookTemplatePreview(template, sample)`；
  2. `web/packages/api-client/src/`：
     - 新增 `aiPreviewFrequency(input)`（`POST /api/v1/ai/preview-frequency`）、`aiChat` 透传可选 `prev_summary` 与 `limit`、`dryRunRule(input)`、`batchToggleRules(ids, status)`、`previewWebhookTemplate(template)`；
     - 扩展 `WebhookEndpoint` 类型含 `quietHoursJson`、`batchWindowSec`、`healthStatus`、`consecutiveFailures`、`lastErrorAt`；
     - `ws.ts`：识别 `sub_ack` 确认帧并追踪 `pong` RTT（`lastRttMs`）暴露给 UI；
  3. `web/packages/web-core/src/`：新增共享自选股分组 Store（`watchlist.ts`，持久化至 `localStorage`，提供 `groups`/`activeGroupId`/`addSymbols`/`removeSymbols`/`createGroup`/`deleteGroup`），供 Batch 2 的 `p2-pc-screener`、`p2-pc-market`、`p2-h5-rules-quotes` 统一消费（彻底避免选股页加自选与行情页不同步）；
  4. 补齐 Vitest 单测。
- **验收**：`cd web && npm run check && npm run typecheck && npm test`

---

## §P1-12：`p1-web-admin-users`（管理后台新增用户治理与禁用/解禁页）
- **Owned Files**：`web/apps/admin/**`
- **必改项**：
  1. 新增 `src/features/users/`（接入 `GET /api/v1/admin/users`、`POST /api/v1/admin/users/{id}/disable`、`POST /api/v1/admin/users/{id}/enable`），支持关键词搜索、状态筛选、分页列表、带二次确认的禁用/启用操作与审计结果提示；
  2. 在 `src/app/app.tsx` 侧栏菜单与路由接入「用户治理」Tab。
- **验收**：`cd web && npm run check && npm run typecheck && npm run build:admin`

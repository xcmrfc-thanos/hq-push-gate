# 数据模型与接口契约

> 项目：hq-push-gate 智析平台 | 版本：V2.1 冻结基线
>
> 统一设计和验收口径见 [07-设计基线与验收口径](./06-slo-and-baseline.md)。

## 1. Protobuf 消息定义（内部链路）

> 权威契约以 `flink/src/main/proto/hq/v1/*.proto`（buf 管理、随契约冻结变更走 ADR）为准，本节为文档节选——与代码冲突时以 proto 为准。

```protobuf
syntax = "proto3";
package hq.v1; // 注：文档节选笔误已修正（proto 实际为 hq.v1，2026-09-07 Step1 D04-1）

enum Market { A_SHARE = 0; HK = 1; US = 2; CRYPTO = 3; }

// 标准化行情 tick —— 全链路统一携带 market
message Tick {
  Market market       = 1;
  string symbol       = 2;   // 600000 / AAPL / 00700 / BTC-USDT
  string exchange     = 3;
  int64  timestamp_ms = 4;
  double last_price   = 5;
  double open         = 6;
  double high         = 7;
  double low          = 8;
  double pre_close    = 9;   // 昨收，用于涨跌幅
  double volume       = 10;  // 累计成交量
  double amount       = 11;  // 累计成交额
  string trace_id     = 12;  // 链路 trace_id（Kafka header/proto 传播，ADR-045）
}

message Kline {                       // 周期闭合K线
  Market market       = 1;
  string symbol       = 2;
  int32  period_min   = 3;   // 1/5/15/30/60/1440(日)
  int64  begin_ts_ms  = 4;
  double open = 5; double high = 6; double low = 7; double close = 8;
  double volume = 9; double amount = 10;
  string trace_id = 11;  // 窗口内最后一条 tick 的 trace_id
}
// 量额口径：Tick.volume/amount 为累计值；Flink KlineJob 以跨窗口累计值差值生成 1m bar，
// 查询侧 5m/15m/60m/日 K 再由 1m 滚动聚合（不应对累计 tick 直接求和）。

// 规则广播（Flink broadcast stream 消费）
message RuleMsg {
  string rule_id      = 1;   // UUIDv7 标准带横线字符串（ADR-044）
  int64  version      = 2;   // 单调递增，幂等去重
  string op           = 3;   // UPSERT / DELETE
  Market market       = 4;
  string symbol       = 5;
  RuleType type       = 6;   // PRICE_ABOVE/PRICE_BELOW/PRICE_RANGE/PCT_CHANGE/INDICATOR
  string condition    = 7;   // 条件 JSON（schema v2 见 ADR-042/docs/product/02-plans-and-channels.md §11）：{"threshold":12.5} 或
                             //   {"indicator":"VOLUME","op":">","value":1e6}；公共叠加字段 once/session/expire_at；
                             //   PCT_CHANGE 规范形 = 正幅值 + direction(up/down/both)；组合(all/any)仅查询侧
  int32  cooldown_sec = 8;   // 防抖冷却
}

// 条件 schema v2 要点（ADR-042，权威全量定义 = docs/product/02-plans-and-channels.md §11 + proto/fixtures/conditions/valid_rule.json）：
// 1. 数值一律有界：|threshold| ≤ 1e6(价)/100(pct)/1e12(量)，恒为正幅值（负值输入由解析/校验层归一化）；
// 2. 查询侧条件含 "type" 字段（ai-query condition.py）；规则侧 type 在 RuleMsg，condition 无 "type"；
// 3. 规则侧仅扁平条件（biz RuleConditionValidator 拒绝 all/any），畸形条件 400 拒绝不入库；
// 4. once/session/expire_at 为可选叠加字段，Flink 实时路径当前未强制（登记项）。

// 告警事件（notify 消费）
message AlertEvent {
  string event_id     = 1;   // r{rule_id}-v{rule_version}-w{trigger_window}
  string rule_id      = 2;   // UUIDv7
  int64  version      = 3;
  Market market       = 4;
  string symbol       = 5;
  string title        = 6;
  string detail_json  = 7;   // 触发时快照：价格/指标值/时间
  int64  trigger_ts   = 8;
  string trace_id     = 9;   // 触发 tick 的 trace_id（Flink 透传）
}

message AlertDelivery {
  string delivery_id  = 1;   // event_id + ":u" + user_id
  string event_id     = 2;
  string user_id      = 3;   // UUIDv7
  Market market       = 4;
  string symbol       = 5;
  string title        = 6;
  string detail_json  = 7;
  int64  trigger_ts   = 8;
  string trace_id     = 9;   // 事件 trace_id（notify → ws_push）
}

message WsPushMsg {                   // 固定 ws_push topic，按 gateway_slot 路由
  string gateway_id = 1;
  uint32 gateway_slot = 2;
  string trace_id = 6;                 // 推送链路 trace_id
  oneof payload { QuoteBatch quotes = 3; AlertDelivery alert = 4; Kline kline = 5; }
}
message QuoteBatch { repeated Tick ticks = 1; }  // 合并窗口内每 symbol 只保留最新
```

## 2. Kafka Topic 规划

| Topic | 分区 | Key | 保留 | 生产者 | 消费者 |
|---|---|---|---|---|---|
| `tick_raw` | 24 | market+symbol | 3d | hq-gateway | 计算引擎（go: market-worker / flink: Flink）、market-worker(push/ingest)（独立消费组） |
| `rule_bcast` | 1（广播语义） | — | 3d | notify(内置 Outbox 中继) / 对账任务 | market-worker(go) / Flink(flink) |
| `alert_event` | 12 | rule_id | 3d | market-worker(go) / Flink(flink) | notify（内嵌 alert-inbox 落库+投递）、market-worker（归档 CK `alert_event_detail`） |
| `snapshot_kline` | 12 | market+symbol | 3d | market-worker(go) / Flink(flink) | market-worker(ingest/push) |
| `ws_push` | 64 个固定分区 | gateway_slot | 1h | market-worker(push)、notify | ws-gateway 按租约手动消费对应分区 |
| `notify_retry` | 6 | — | 3d | notify | notify（重试组） |
| `dead_letter` | 3 | — | 7d | 全部 | 监控 + 人工修复 |

## 3. PostgreSQL 18 DDL（业务库，UTF-8，ADR-043）

> 版本注记（2026-12-29）：OLTP 业务库已由 ADR-043 全量迁移至 **PostgreSQL 18**；**完整权威 DDL（20 张业务表 + `alert_record_cursor_seq` 序列，`pg_trgm` 扩展，JSONB / TIMESTAMPTZ / UUIDv7 主键，ADR-044/051）以 `migrations/postgres/0001_init.sql` 为准**，下方节选仅展示核心表结构语义。
> v1.0.0 基线新增与优化：启用 `pg_trgm` 支撑名称/行业/概念/用户名 GIN 模糊索引；新增日频评分输入与结果三表 **`symbol_fundflow_daily`**、**`symbol_event_daily`**、**`symbol_score_latest`**；移除冗余索引并新增 `fewshot_sample` 唯一索引 **`uk_fewshot_question`**。
> 迁移命名统一为 4 位零填充（`0001_init.sql`，ADR-051/052），由 `scripts/migrate/apply.sh`（advisory lock + SHA-256 checksum）按 base-10 严格序执行；90 天 `alert_event_detail` 归档表已并入 `migrations/clickhouse/0001_init.sql`。

```sql
CREATE TABLE market_dict (            -- 市场元数据（Flink 窗口参数来源）
  market        VARCHAR(16) PRIMARY KEY,
  name          VARCHAR(32) NOT NULL,
  timezone      VARCHAR(32) NOT NULL,
  sessions_json JSON        NOT NULL,  -- 交易时段/交易日历引用
  tick_size     DECIMAL(10,4) NOT NULL,
  enabled       TINYINT DEFAULT 1
);

CREATE TABLE symbol_meta (
  market  VARCHAR(16) NOT NULL,
  symbol  VARCHAR(32) NOT NULL,
  name    VARCHAR(64) NOT NULL,
  PRIMARY KEY (market, symbol)
);

CREATE TABLE "user" (
  id            UUID PRIMARY KEY DEFAULT uuidv7(),
  username      VARCHAR(64) NOT NULL UNIQUE,
  password_hash VARCHAR(128) NOT NULL,
  role          VARCHAR(16) NOT NULL DEFAULT 'USER',  -- USER/ADMIN
  status        TINYINT DEFAULT 1,
  created_at    DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE alert_rule (
  id           UUID PRIMARY KEY DEFAULT uuidv7(),
  user_id      UUID NOT NULL,
  market       VARCHAR(16) NOT NULL,
  symbol       VARCHAR(32) NOT NULL,
  rule_type    VARCHAR(32) NOT NULL,
  condition    JSON NOT NULL,          -- 结构化条件，与 RuleMsg.condition 一致
  cooldown_sec INT DEFAULT 60,
  status       TINYINT DEFAULT 1,      -- 1启用 0停用
  version      BIGINT NOT NULL DEFAULT 1,
  KEY idx_user (user_id),
  KEY idx_symbol (market, symbol, status)
);

CREATE TABLE outbox_event (             -- 业务事务与 Kafka 发布的可靠桥接
  id              UUID PRIMARY KEY DEFAULT uuidv7(),
  aggregate_type  VARCHAR(32) NOT NULL, -- RULE / GROUP / SUBSCRIPTION
  aggregate_id    UUID NOT NULL,
  event_type      VARCHAR(64) NOT NULL, -- RULE_UPSERT / RULE_DELETE
  event_key       VARCHAR(128) NOT NULL,
  payload         JSON NOT NULL,        -- 与 RuleMsg 等公共契约对应的业务载荷
  status          VARCHAR(16) NOT NULL DEFAULT 'PENDING', -- PENDING/PUBLISHED/FAILED
  retry_count     INT NOT NULL DEFAULT 0,
  next_retry_at   DATETIME(3) NOT NULL,
  published_at    DATETIME(3) NULL,
  last_error      VARCHAR(512) NULL,
  created_at      DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at      DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_event_key (event_key),
  KEY idx_publish (status, next_retry_at, id)
); -- 与业务写入同一事务；notify 内置 Outbox 中继成功发 Kafka 后再标记 PUBLISHED

CREATE TABLE alert_record (            -- 用户投递记录（notify 内嵌 alert-inbox 的落库表）
  id         UUID PRIMARY KEY DEFAULT uuidv7(),
  delivery_id VARCHAR(160) NOT NULL UNIQUE, -- event_id + ":u" + user_id
  event_id   VARCHAR(128) NOT NULL,         -- r{rule_id}-v{version}-w{window}
  rule_id    UUID NOT NULL,
  user_id    UUID NOT NULL,
  market     VARCHAR(16) NOT NULL,
  symbol     VARCHAR(32) NOT NULL,
  title      VARCHAR(128),
  trigger_at DATETIME(3) NOT NULL,
  status     VARCHAR(16) NOT NULL DEFAULT 'PENDING', -- PENDING/SENT/ACKED/EXPIRED
  cursor_id  BIGINT NOT NULL,          -- 全局投递序号（单调递增，补拉游标）
  KEY idx_user_time (user_id, trigger_at),
  KEY idx_user_cursor (user_id, cursor_id, status),
  KEY idx_event (event_id)
); -- 运维口径：按日滚动清理，保留 72h；超窗未 ACK 置 EXPIRED；明细由 market-worker 归档 ClickHouse alert_event_detail（90d TTL）

CREATE TABLE watch_group (
  id UUID PRIMARY KEY DEFAULT uuidv7(), user_id UUID NOT NULL,
  name VARCHAR(64) NOT NULL, group_type TINYINT DEFAULT 0,  -- 0手动 1条件自动
  condition JSON NULL,
  KEY idx_user (user_id)
);
CREATE TABLE watch_group_item (
  group_id UUID NOT NULL, market VARCHAR(16) NOT NULL,
  symbol VARCHAR(32) NOT NULL, added_at DATETIME DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (group_id, market, symbol)
);
```

### 四维客观评分相关表（`migrations/postgres/0001_init.sql` #18~#20）

| 表名 | 主键 | 关键列与用途 |
|---|---|---|
| `symbol_fundflow_daily` | `(market, symbol, trade_date)` | `main_net_inflow`、`main_inflow_pct`、`turnover_rate`、`volume_ratio`；资金面 1/3/5 日输入 |
| `symbol_event_daily` | `(market, symbol, trade_date)` | `event_count`、`positive_count`、`negative_count`、`neutral_count`、`highlights_json`；消息面规则统计输入 |
| `symbol_score_latest` | `(market, symbol)` | `score_date`、`total_score`、`fundamental_score`、`capital_score`、`news_score`、`behavior_score`、`weights_json`、`factors_json`；支撑 `idx_score_latest_rank (market, total_score DESC)` |

### 端点健康度与静默时段字段（`migrations/postgres/0001_init.sql`）

| 表 | 新增字段 | 类型 / 默认值 | 语义 |
|---|---|---|---|
| `user_webhook_endpoint` | `quiet_hours_json` | `TEXT`（可空） | 静默时段 JSON：`{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`（支持跨午夜；`null`/空串=关闭） |
| `user_webhook_endpoint` | `batch_window_sec` | `INTEGER NOT NULL DEFAULT 0` | 短窗口聚合合并秒数（0=不聚合） |
| `user_webhook_endpoint` | `health_status` | `VARCHAR(16) NOT NULL DEFAULT 'healthy'` | 端点健康度状态 |
| `user_webhook_endpoint` | `consecutive_failures` | `INTEGER NOT NULL DEFAULT 0` | 连续失败次数（熔断判定） |
| `user_webhook_endpoint` | `last_error_at` | `TIMESTAMPTZ`（可空） | 最近一次失败时间 |
| `user_vip` | `quiet_hours_json` | `TEXT`（可空） | 用户级静默时段 JSON（形态同上） |
| `user_vip` | `daily_push_limit` | `INTEGER NOT NULL DEFAULT 0` | 每日推送上限（0=不限） |

辅助索引：`idx_hook_ep_user_health (user_id, health_status)`。兼容未迁移单测库的查询须使用 `COALESCE` 读取新增列。

### 数据保留与清理（数据生命周期治理，版本演进记录 §1.1 #19）

| 表 | 策略 | 默认保留期 | 载体 |
|---|---|---|---|
| outbox_event | 仅删 `status='PUBLISHED'` 且 `published_at` 超期的行；PENDING/FAILED 保留供排查/重放 | 7d（`NOTIFY_OUTBOX_RETENTION`） | notify 内置 Outbox 清理 Job：每小时扫描，单批 1000（`NOTIFY_OUTBOX_CLEANUP_*`） |
| notify_send_log | 按 `created_at` 批量删除 | 90d（`NOTIFY_SEND_LOG_RETENTION`） | notify 清理 Job：每小时扫描，单批 1000（`NOTIFY_CLEANUP_*`） |
| alert_record | 不物理删除：超过 72h 补拉保留窗口的行置 `EXPIRED`（补拉按 cursor+窗口判空，旧行不参与投递） | 永久（阶段 起按量评估归档） | notify ExpireStale 扫描（docs/architecture/06-slo-and-baseline.md §6） |
| tick/kline（CK） | TTL 12 个月 + S3 归档设计（docs/architecture/01-overview.md §3 数据维度） | 见 §4 DDL | ClickHouse TTL |

清理索引：V9 迁移为 outbox_event 增加 `(status, published_at)`、为 notify_send_log 增加 `(created_at)`；删除按批 LIMIT 执行以控制单事务锁窗口，指标 `outbox_cleanup_deleted_total` / `notify_send_log_cleanup_total`。

## 4. ClickHouse DDL（时序明细）

```sql
-- 权威 DDL 以 migrations/clickhouse/0001_init.sql 为准（以下反映关键引擎、分区、TTL 与跳数索引）
-- 1. tick_local：ReplacingMergeTree(ingest_version)，12 个月 TTL，新增 idx_tick_ts_ms minmax(4) 跳数索引
CREATE TABLE IF NOT EXISTS tick_local (
  event_id       String,
  ingest_version UInt64,
  market         LowCardinality(String),
  symbol         LowCardinality(String),
  ts_ms          Int64,
  last_price     Float64, open Float64, high Float64, low Float64, pre_close Float64,
  volume         Float64, amount Float64,
  INDEX idx_tick_ts_ms ts_ms TYPE minmax GRANULARITY 4
) ENGINE = ReplacingMergeTree(ingest_version)
PARTITION BY (market, toYYYYMM(toDateTime(intDiv(ts_ms, 1000))))
ORDER BY (market, symbol, ts_ms, event_id)
TTL toDateTime(intDiv(ts_ms, 1000)) + INTERVAL 12 MONTH;

-- 2. kline_local：begin_ts minmax(4) 跳数索引，5 年 TTL，ORDER BY (market, symbol, period_min, begin_ts)
CREATE TABLE IF NOT EXISTS kline_local (
  event_id       String, ingest_version UInt64,
  market         LowCardinality(String), symbol LowCardinality(String),
  period_min     UInt16, begin_ts Int64,
  open Float64, high Float64, low Float64, close Float64,
  volume Float64, amount Float64,
  INDEX idx_kline_begin_ts begin_ts TYPE minmax GRANULARITY 4
) ENGINE = ReplacingMergeTree(ingest_version)
PARTITION BY (market, period_min, toYYYYMM(toDateTime(intDiv(begin_ts, 1000))))
ORDER BY (market, symbol, period_min, begin_ts)
TTL toDateTime(intDiv(begin_ts, 1000)) + INTERVAL 5 YEAR;

-- 3. stock_daily：按年分区 (market, toYear(date))，10 年 TTL
-- 4. stock_snapshot_latest：7 天 TTL DELETE，idx_snap_ts_ms minmax(4)，物化视图保留 tick_local.ingest_version
-- 5. stock_daily_indicator：3 年 TTL，按 (market, toYYYYMM(date)) 分区
-- 6. stock_daily_score：3 年 TTL，日频四维客观评分宽表（含 Float32 四维分与 factors_json）
CREATE TABLE IF NOT EXISTS stock_daily_score (
  market            LowCardinality(String),
  symbol            LowCardinality(String),
  date              Date,
  total_score       Float32,
  fundamental_score Float32,
  capital_score     Float32,
  news_score        Float32,
  behavior_score    Float32,
  factors_json      String,
  ingest_version    UInt64
) ENGINE = ReplacingMergeTree(ingest_version)
PARTITION BY (market, toYYYYMM(date))
ORDER BY (market, symbol, date)
TTL date + INTERVAL 3 YEAR DELETE;
-- 7. alert_event_detail：90 天 TTL 告警触发明细归档表（原独立 Doris 表已迁移合并至此，ADR-052）
CREATE TABLE IF NOT EXISTS alert_event_detail (
  event_id       String,
  ingest_version UInt64,
  rule_id        String,
  user_id        String,
  market         LowCardinality(String),
  symbol         LowCardinality(String),
  trigger_price  Float64,
  trigger_at     DateTime64(3),
  channels       String,
  status         LowCardinality(String)
) ENGINE = ReplacingMergeTree(ingest_version)
PARTITION BY (market, toYYYYMM(trigger_at))
ORDER BY (market, rule_id, trigger_at, event_id)
TTL toDateTime(trigger_at) + INTERVAL 90 DAY DELETE;
```

未来若需跨多维表 BI 分析，可在外部按需部署 Doris 并经 ClickHouse / PostgreSQL External Catalogs 挂载，主仓库不再维护 Doris 迁移与运行时。

## 5. Redis Key 设计

| Key | 类型 | 内容 | TTL |
|---|---|---|---|
| `snap:{market}:{symbol}` | Hash | 完整字段：`last`, `open`, `high`, `low`, `pre_close`, `pct`, `vol`, `amount`, `amplitude`, `ts`（`market-worker` 批量写） | 1d |
| `kline:cur:{market}:{symbol}:{period}` | String(JSON) | 当前未闭合K线 | 1d |
| `sub:{userId}` | Set | 订阅的 market:symbol 集合 | 会话 |
| `conn:{userId}` | String | 所在 ws-gateway 实例 ID | 心跳×3 |
| `gwsubs:{gatewayId}` | Set | 该实例需要的 symbol 集合（订阅聚合） | 会话 |
| `symgw:{market}:{symbol}` | Set | 订阅该 symbol 的 ws-gateway 实例集合（market-worker 路由索引） | 心跳×3 |
| `gwidslots:{gatewayId}` | Set | 实例租约持有的 ws_push 槽位集合 | 租约期 |
| `user_vip:{userId}` | String(JSON) | 套餐快照（planType/到期），VipCache 写路径同步 | 5min |
| `llm:quota:*:{date}` / `llm:ch:{id}:*` | 计数/标记 | LLM 日配额与渠道熔断态（ai-query） | CST 当日 / 冷却期 |
| `open:ws:{ticket}` | String | 开发者 WS 一次性票据（取后即焚） | 60s |
| `cool:{ruleId}` | String | 冷却标记 | cooldown_sec |
| `rl:{scope}:{id}` | 计数 | 限流（网关兜底/服务级） | 窗口 |
| `aicond:v2:{hash}` | String | AI 筛选条件缓存（v2 规范形，ADR-042；v1 键随 TTL 自然淘汰） | 30min |

> 注（审计校准）：`sub:{userId}` 已在代码中无使用（订阅聚合走 gwsubs/symgw 两级索引），保留仅为兼容旧客户端约定，禁止新代码依赖；
> slot 消费 offset 存 PostgreSQL/Redis 由 ws-gateway `offset_store` 管理，不占用本表命名空间。

## 6. REST API（/api/v1，JWT）

> 版本注记（2026-09-07 契约登记补全）：本节由 docs/architecture/05-security-and-api.md-接口与安全规范 §1 统一口径——
> 公网规范路径一律 `/api/v1/*`（`/ai/query` 仅是 APISIX 短别名，契约文档只登记规范路径）；
> 开放面为 `/open/v1/*`（AK/SK 签名，docs/architecture/05-security-and-api.md §5）；内部面 `/internal/*` 不出公网、不版本化。
> 错误码注册表见 docs/architecture/05-security-and-api.md §3。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | /auth/register, /auth/login, /auth/refresh | 注册/登录/换发 |
| GET | /auth/ws-ticket | WS 短 token（演示辅助） |
| GET | /quote/snapshot?market=&symbols= | 批量最新快照（≤50 symbol） |
| GET | /quote/kline?market=&symbol=&period=&start=&end=&limit= | 历史K线（Redis 缓存 → CK 直查，全参数绑定） |
| GET | /quote/search?keyword= | 标的搜索 |
| GET/POST | /rules, /rules/{id} (PUT/DELETE) | 预警规则 CRUD（变更触发 bcast） |
| PATCH | /rules/{id}/status | 启停 |
| GET | /alerts?cursor=&limit= | 告警补拉（返回未 ACK 且未过期的投递，按 delivery_id 幂等；补拉窗口 72h） |
| POST | /alerts/ack | ACK 投递（ws-gateway/前端回调） |
| POST | /alarm/subscribe, DELETE ?subscribeKey=, GET | 订阅糖衣 API（docs/product/02-plans-and-channels.md §3.2） |
| GET/POST | /developer/config, POST /config/rotate, PUT /config/push | 开发者接入配置（JWT 用户面；secret 一次下发） |
| GET | /me/plan | 我的套餐（docs/product/02-plans-and-channels.md §3） |
| PUT | /me/bindings/email, /me/bindings/phone, /me/bindings/webhooks | 自助绑定（email/phone/钉钉/飞书 webhook） |
| POST | /api/v1/ai/query | 自然语言筛选（docs/architecture/05-security-and-api.md 规范路径；`/ai/query` 为 APISIX 别名）；响应含 condition(schema v2)/symbols/condition_version |
| GET | /api/v1/ai/meta | 白名单元数据（静态只读：类型/字段边界/订阅映射 rule_type，v1.0 meta 驱动前端契约） |
| POST | /api/v1/ai/screen | 条件直查（v1.0 编排器执行口：规范化条件 JSON 跳过 LLM 直接筛 CK，支持 all/any 组合树；非法 422） |
| POST | /api/v1/ai/preview-frequency | AI 条件命中频次预览（15m Redis 缓存；请求 `{condition, filters?, market?, days?}`） |
| GET | /api/v1/scores/{market}/{symbol}?days=30 | 统一四维客观评分详情 + ClickHouse `stock_daily_score` 历史曲线（`ai-query`，3 MB 快照优先 + PG 回退；`days` ∈ [1,120]，含固定 `SCORE_DISCLAIMER`） |
| POST | /api/v1/scores/batch | 统一批量查询最新四维客观评分（`ai-query`，请求 `{market, symbols:[...]}`，上限 **200** 标的，快照优先 + 单次 PG `ANY` 回退，含 `SCORE_DISCLAIMER`） |
| POST | /api/v1/rules/dry-run | 规则 Dry-Run 试跑（→ `{code:0, data:{matched, currentPrice, currentPct, currentVolume, currentAmount, reason}}`） |
| POST | /api/v1/rules/batch-status | 规则批量启停（请求 `{ids:[...], status:0 或 1}`） |
| POST | /api/v1/hooks/endpoints/preview-template | Hook 端点模板实时预览（请求 `{endpointType, templateBody}` → `{code:0, data:{rendered, sample}}`） |
| POST | /api/v1/admin/users/{id}/disable | 管理端禁用用户（配套 `/enable` 启用） |
| POST | /admin/bench/tick-source | 模拟源调压（管理员） |
| POST | /admin/bench/users, /admin/bench/rules | 批量造压测用户/规则 |
| GET | /admin/metrics/overview | 链路观测汇总 |
| POST | /admin/commerce/grant | 套餐发放（管理员，X-Internal-Token+审计） |
| POST | /open/v1/ws-ticket | 开放面 WS 一次性票据（AK/SK 签名） |
| GET | /open/v1/developer/config | 开放面开发者配置（脱敏） |
| GET | /open/v1/alarm/subscriptions | 开放面 API 订阅列表 |

内部面（`/internal/*`，X-Internal-Token，不出公网；完整清单以服务代码为准）：
`POST /ingest/ticks`（hq-gateway）、`POST /internal/bench/tick-source`（hq-gateway）、
`GET/POST /internal/alerts(/ack)`、`POST /internal/hooks/dmail|sms`、`GET/PUT /internal/v1/channels(/mail|sms)`、`POST /internal/v1/channels/mail/test`（notify）、
`GET/POST/PUT /internal/v1/llm/providers(/models)`、`GET /internal/v1/fewshot(/stats)`、
`PATCH /internal/v1/fewshot/{id}`（ai-query，few-shot 样本标注；补条件过白名单校验）、
`POST /internal/v1/ai/cache/refresh`（ai-query，即时触发 `MarketSnapshotStore` 温刷 + 热刷，供日评分 CronJob 完成后调用）、
`GET /internal/v1/stats/delivery`（notify，按规则聚合投递/ACK/过期，数据源 alert_record）。

> ⚠️ 契约已登记但代码未实现（待决策）：`GET/POST /groups, /groups/{id}/items`（分组管理，FR-4.1 优先级1，无 GroupController）、
> `GET /api/v1/alarm/history`（docs/product/02-plans-and-channels.md §7 承诺，未实现）——未实现项以 版本演进记录 §1.1 登记为准，勿按契约表直接对接。

统一响应：`{code, msg, data}`；错误码注册表见 docs/architecture/05-security-and-api.md §3（4xxxx 客户端、5xxxx 服务端、503xx 降级附 stale 标记）。

产品跃迁新增接口冻结契约（字段名与 JSON 形态不得私自变更）：

| 接口 | 请求体 | 成功响应 `data` |
|---|---|---|
| `POST /api/v1/ai/preview-frequency` | `{condition, filters?, market?, days?}` | `{days, avg_daily, max_daily, min_daily, recent:[{date, hits}], note?}` |
| `POST /api/v1/rules/dry-run` | 规则条件（与规则 CRUD 同条件 schema） | `{matched, currentPrice, currentPct, currentVolume, currentAmount, reason}` |
| `POST /api/v1/rules/batch-status` | `{ids:[...], status:0 或 1}` | 批量操作结果 |
| `POST /api/v1/hooks/endpoints/preview-template` | `{endpointType, templateBody}` | `{rendered, sample}` |
| `POST /api/v1/admin/users/{id}/disable` | 无（路径参数 `id`；配套 `/enable`） | 用户治理结果（管理端） |

> 条件 schema 共享夹具见 `proto/fixtures/conditions/valid_rule.json`（及同目录 `invalid_rule.json`、`valid_query.json`、`invalid_query.json`）：20 类条件中 `ABOVE_MA`/`VOL_RATIO_ABOVE`/`CONSEC_DOWN`/`MACD_DEATH` 为日频查询专属（仅 `valid_query`）；`AMPLITUDE_ABOVE`/`LIMIT_UP` 为实时可订阅条件（同时进入 `valid_query` 与 `valid_rule` 的 `INDICATOR` 形态）。

> 完整 PostgreSQL / ClickHouse DDL 以 `migrations/postgres/0001_init.sql` 与 `migrations/clickhouse/0001_init.sql`（含 90 天 `alert_event_detail` 归档表）为准，
> 本节 §3/§4 为基线节选；历史演进见 [07-adr.md](./07-adr.md) 与 [08-adr-v1-perf-scoring.md](./08-adr-v1-perf-scoring.md)。
> **ID 类型（ADR-044）**：`migrations/postgres/0001_init.sql` 已将全部业务主键与引用列（user_id/rule_id/
> radar_id/endpoint_id/...）统一为 `UUID DEFAULT uuidv7()`（标准带横线小写字符串）；`alert_cursor_seq.id`
> 与 `cursor_id`/`next_cursor_id` 仍为 BIGINT 单调补拉游标，不随主键变更。

## 7. WebSocket 协议（/ws，WSS 握手时带 token）

```
C→S {"type":"sub","symbols":["A_SHARE:600000","A_SHARE:000001"]}
C→S {"type":"unsub","symbols":[...]}
C→S {"type":"ping"}                        # 30s 心跳
S→C {"type":"pong"}
S→C {"type":"quote","data":[{symbol,last,pct,vol,ts},...]}   # 批量合并帧（权益差频 free 10s / vip 3s，v1.0；market-worker 合并窗口默认 200ms）
S→C {"type":"kline","data":{symbol,period,begin_ts,open,high,low,close,volume,amount}}  # 周期闭合 bar（v1.0 落地，字段对齐 proto Kline）
  # channels 订阅（v1.0 启用预埋字段，修订记录见 ADR-041）：
  # C→S {"type":"sub","symbols":["A_SHARE:600000"],"channels":["kline@1m"]}
  # 命名：<类型>@<period_min>，枚举 quote@3s(默认)/kline@1m/3m/5m/15m/30m/60m/1d（后六项数据源就绪后启用）
  # 权益（v1.0，docs/product/02-plans-and-channels.md §3.4）：free 仅 kline@1m + quote 合并帧 10s；kline@3m+ 与 quote 3s 需 vip（vip1~3）——
  #   超档 channel 被 ws-gateway 忽略；权益数据走 Redis user_vip:{id}，5min 复核（ADR-040）
  # 兼容：缺省 channels = 纯 quote 行为，老客户端零感知
  # 闭合判定：floor(ts/period_ms) 窗口切换即闭合上一根（数据驱动）；亚分钟 3s/10s 仅实时流不落 CK
S→C {"type":"alert","data":{deliveryId,eventId,ruleId,symbol,title,detail,ts}}  # ruleId 为 UUIDv7 字符串
 C→S {"type":"ack","deliveryId":"..."}
S→C {"type":"sys","data":{"code":"drain"}}  # 实例缩容通知，引导重连
```

约定：

1. 单连接订阅上限 200 symbol；帧速率上限 20 帧/s；
2. 告警消息客户端按 `deliveryId` 幂等去重，收到后发送 ACK（重连补拉 REST `/alerts?cursor=` 可能重发）；
3. 重连：1s 起指数退避（1/2/4/8...上限 60s）+ 随机抖动；重连成功先 REST 快照再订阅；
4. 页面不可见（H5）：`unsub` 取消行情订阅；告警仍经 alert-inbox 独立投递（不依赖 sub channels，勿发 `channels:["alert"]`——channels 枚举仅 quote@3s/kline@*）。

## 8. 可观测性埋点（关键指标）

| 指标 | 采集点 |
|---|---|
| tick 链路延迟分解（gateway→kafka→flink→notify→client） | 各段 Prometheus histogram（客户端回传接收时间戳） |
| Kafka lag / 积压 | kafka_exporter |
| Flink 算子延迟、checkpoint 耗时/失败 | Flink metrics |
| ws 在线连接数、推送成功率、帧速率 | ws-gateway 自暴露 /metrics |
| 缓存命中率、查询 P99 | 业务服务 |
| 模拟源注入速率 | 发生器自暴露 |

> 实现现状（审计注记）：本表为目标态指标全集。已落地：连接数/推送/渠道投递/LLM 网关等
> Counter/Gauge（各服务 obs.NewMetrics()）、Flink/CK/Kafka 导出器；**tick 链路各段延迟
> Histogram 未实现**（packages/obs 已备 helper，无注册点），随 M4 压测接入。

## 9. 事件契约、幂等/去重与回放原则（ADR-047）

> 本节区分「当前已实现（proto/代码/脚本可查证）」与「待演进（尚未实现，不得按现状对接）」。
> 分层存储职责、组件选型评估触发条件与非目标见 [ADR-047](./07-adr.md)。

### 9.1 事件标识与字段（当前已实现）

| 载体 | 当前契约字段 | 语义与现状 |
|---|---|---|
| `RuleMsg`（`rule_bcast`） | `rule_id`（UUIDv7）、`version`、`op`（UPSERT/DELETE）、`condition`、`cooldown_sec`；不带 `user_ids` | 规则变更由 PostgreSQL `outbox_event` 同事务写入、notify 内置 Outbox 中继至少一次发布；`version` 按规则单调递增，计算引擎（`go`/`flink`）仅接受更高版本（旧/同版本幂等丢弃）；`rule_bcast` 单分区保留 3d 且启用 `compact`，支持冷重启重建规则状态。 |
| `AlertEvent` | `event_id`、`rule_id`、`version`、`trigger_ts`、`detail_json`、`trace_id` | `event_id = r{rule_id}-v{rule_version}-w{trigger_window}`（`trigger_window = 触发 tick 的秒级时间戳 ts/1000`）；`trigger_ts` 为触发 tick 的事件时间毫秒；`detail_json` 为触发时快照。 |
| `AlertDelivery` | `delivery_id`、`event_id`、`user_id`（UUIDv7）、`trigger_ts`、`trace_id` | `delivery_id = event_id + ":u" + user_id`；`alert_record.delivery_id` 唯一约束落库幂等；一次事件面向一个用户唯一投递。 |
| `Tick` | `timestamp_ms`、`last_price` 等行情字段、`trace_id` | `timestamp_ms` 是行情事件时间；**Tick 契约当前无独立 `event_id` 字段**，CK 幂等键由 market-worker 派生为 `market:symbol:ts_ms`；无独立到达时间字段。 |
| `Kline` | `begin_ts_ms`、OHLCV、`trace_id` | 窗口起点事件时间；`trace_id` 取窗口内最后一条非空 tick；CK `event_id = market:symbol:period_min:begin_ts`；**Kline 契约当前无独立 `event_id` 字段**。 |
| `WsPushMsg` | `gateway_id`、`gateway_slot`、`trace_id`、`oneof{quotes, alert, kline}` | 固定 64 槽位 `ws_push`（保留 1h）；`quotes` 为合并窗口内每 symbol 最新（可丢旧保新），`alert` 内嵌 `AlertDelivery.delivery_id`，`kline` 为闭合 bar；告警幂等由内嵌 `delivery_id` 承担。 |
| 链路追踪 | 上述 5 类消息的 `trace_id`；Kafka header `traceparent` / W3C `traceparent` | 按 ADR-045/048 在 `hq-gateway → Kafka → 计算引擎(go/flink) → notify/market-worker → ws-gateway` 透传，header 优先、proto 字段兜底；日志写入 trace_id。 |

### 9.2 事件时间 vs 到达时间、乱序与迟到

**当前已实现**

- Flink 生产作业以 `Tick.timestamp_ms` 作为事件时间：`TickRuleJob` / `KlineJob` 使用 `WatermarkStrategy.forBoundedOutOfOrderness(5s)` + `withTimestampAssigner(Tick.timestamp_ms)`；`KlineJob` 额外配置 `withIdleness(10s)` 与 1s 周期 watermark 发射。
- `KlineWindowFunction` 按事件时间自然分钟闭合，已闭合窗口（`windowStart <= lastClosedStart`）的迟到 tick 直接丢弃，不产出污染 bar；1m 量额按累计值跨窗口差值计算（见 §1）。
- 规则冷却 / `once` / `expire_at` 以 tick 事件时间（`timestamp_ms`）判定；规则匹配按流处理顺序执行，**不做跨窗口乱序重排或迟到补算**。
- **当前无独立到达时间契约字段**：proto 未定义 `arrival_time`/`ingest_ts`/`observed_at`；CK 的 `ingest_version` 是写入版本（tick 写当前微秒时间、Kline 写 `time.Now().UnixMicro()`，回填/重放后到者覆盖），不是到达时间语义；因此目前不能从契约层直接统计「事件时间 vs 到达时间」延迟（§8 注记：tick 链路分段延迟 Histogram 尚未实现）。

**待演进**

- 若需迟到/到达延迟 SLO：在兼容位置新增 `observed_at` / `ingest_ts`（proto 字段或 Kafka header）并补迟到丢弃计数、到达延迟直方图；当前均未实现。
- 如需乱序重排补算或迟到数据侧输出，需单独设计与 ADR，不在现有作业内预埋。

### 9.3 幂等与去重（当前已实现）

| 环节 | 幂等键 / 机制 | 现状说明 |
|---|---|---|
| 规则广播 | `(rule_id, version)` | Flink `RuleMatchFunction.processBroadcastElement` 与 Go 引擎均仅接受 `version` 更大的消息，旧/同版本丢弃；版本切换或 DELETE 清理冷却与 `once` 状态；notify 内置 Outbox 中继至少一次重复发布无害。 |
| 告警落库（alert-inbox） | `alert_record.delivery_id` 唯一 + `ON CONFLICT (delivery_id) DO NOTHING` | 重复 `event_id + user_id` 不重复落库；只有本次真正新插入（`inserted > 0`）才触发邮件/IM/短信外部渠道；重复事件仍可安全重试 WS 路由（`delivery_id` 幂等）。 |
| 告警投递 / 补拉 / ACK | `delivery_id` + 72h 补拉窗口 + `cursor_id` 单调游标 | `alert_record` 状态 PENDING/SENT/ACKED/EXPIRED；`GET /alerts?cursor=` 按 `cursor_id` 补拉未 ACK 未过期记录，超时置 EXPIRED；`POST /alerts/ack` 幂等推进状态。 |
| WS 客户端 | 客户端按 `deliveryId` 有界去重集合 | WS 推送与 REST 补拉共用同一 `DeliveryDeduper`（`web/packages/api-client/src/dedupe.ts`）；每次收到（含重复）都回 ACK，避免上次 ACK 丢失（`web/packages/api-client/src/ws.ts`）。 |
| ClickHouse 明细 | `ReplacingMergeTree(ingest_version)` + 派生 `event_id` | 重复消费/重放依靠后写版本覆盖；查询侧按 `PARTITION BY event_id ORDER BY ingest_version DESC` 取 `row_number` 最新（`KlineService`），不依赖 `FINAL`（docs/architecture/06-slo-and-baseline.md §8）；回填与实时重叠为后写覆盖，不按事件时间排序。 |
| ClickHouse 告警归档 | `alert_event_detail`（`ReplacingMergeTree(ingest_version)`，90 天 TTL） | `market-worker` 批量幂等归档 `alert_event`（受 `MARKET_WORKER_ENABLE_ALERT_ARCHIVE` 控制），按月分区过期自动清理。 |
| Redis 热快照 | 快照按 symbol 最后写入覆盖 | `market-worker` 合并窗口内每 symbol 仅留最新；行情允许丢旧保新，告警不适用该语义（走 `alert-inbox` + `ws_push` + 补拉）。 |
| 生产端约束 | Kafka `acks=all` + Snappy；outbox 至少一次 | `kafka-go` 当前无幂等生产者（生产就绪基线 已登记）；全链路语义为 **at-least-once + 下游幂等**，**不承诺全局 exactly-once**；`notify` 渠道异步队列满时丢弃渠道通知并计数 `notify_dispatch_queue_full_total`（WS/补拉不受影响）。 |

### 9.4 背压、慢消费者与队列指标

**当前已实现**

- Kafka 消费 lag（kafka-exporter）：`KafkaConsumerLagHigh` / `KafkaConsumerLagCritical` / `KafkaConsumerLagGrowing` 告警；
- Flink：backpressure / busy / checkpoint 失败 / 作业重启指标与告警；
- `notify`：重试量、离线积压、死信增长告警与渠道异步队列满计数 `notify_dispatch_queue_full_total`；
- `market-worker`（保留 `quote_push_*` / `ingest_*` 指标名以兼容既有面板）：消费/发布/Redis 快照与路由错误计数、`quote_push_queue_depth`、`quote_push_tick_e2e_latency_ms`、`ingest_ticks_written_total`、`ingest_alert_events_written_total`、`ingest_write_errors_total`；
- `ws-gateway`：连接拒绝、stale 过滤、`ws_slow_consumer_drops_total`、`ws_push_e2e_latency_ms`、ACK 转发成功/失败等计数。

**待演进**

- 端到端全段延迟聚合面板与更细粒度背压自动降级策略仍随压测迭代完善。

### 9.5 快照 + 重放与现有工具

**当前已实现**

- **保留期内的可重放事件日志**：Kafka 7 个 Topic（`tick_raw` 3d、`rule_bcast` 3d、`alert_event` 3d、`snapshot_kline` 3d、`notify_retry` 3d、`dead_letter` 7d、`ws_push` 1h）；独立消费组可按 offset 重放，`rule_bcast` 以 `earliest` 重建广播状态。
- **物化快照**：ClickHouse `tick_local`（TTL 12 个月）/ `kline_local`（5 年 TTL）/ 日频宽表（3 年 TTL）/ `alert_event_detail`（90 天 TTL）、PostgreSQL `alert_record`（72h 补拉快照 + 清理任务）、Redis 热快照（短 TTL，非持久历史）。
- **历史回填**：`scripts/backfill/eastmoney_1m.py` 与 `scripts/backfill/baostock_5m.py` 直接写 ClickHouse `kline_local`（不经过 Kafka/Flink），与实时归档按 `ingest_version` 后写覆盖。
- **现有受控重放/对账工具**：
  - `scripts/ops/replay_dlq.py --mode outbox`：把 `outbox_event` 中 FAILED/DEAD 记录重置为 PENDING + `retry_count=0`，交 `notify` 内置 Outbox 中继重推 `rule_bcast`（默认 dry-run，`--apply` 落库，`limit` ≤ 1000）；`--mode radar` 仅列出失败投递，实际重放走 `POST /api/v1/radars/{id}/logs/{logId}/replay`；
  - `scripts/reconcile/kline_reconcile.py`：`kline-reconcile` CronJob 每工作日 15:30（`30 15 * * 1-5`，不识别交易所节假日）对比**东财日K vs ClickHouse 1m 滚动日K**（按复权基准分组，输出 `data/reconcile/report-<时间戳>.json` 缺口清单）；
  - 告警侧：`GET /alerts?cursor=` 72h 补拉 + ACK，客户端 `deliveryId` 去重（§9.3）。
- **重放原则**：重放必须保留/递增原幂等键（`event_id`/`delivery_id`/`rule version`/派生 CK `event_id`），下游按幂等键吸收；不绕过去重与审计；生产恢复优先 checkpoint/savepoint/受控 offset，脚本重放要求 dry-run/限流/审计。

**待演进（尚未实现，不得声称已有）**

- **tick / `snapshot_kline` 受控重放 → 计算引擎 / market-worker 演练脚本**：当前 Flink `tick_raw` 作业默认 `OffsetsInitializer.latest()`，重放需手工改 offset/savepoint 或新建消费组；通用脚本 `scripts/ops/replay_kafka_ticks.py` 提供默认 dry-run 与 `replay-` 隔离消费组；
- **CK vs 实时 K 线对账**：现有 `kline_reconcile.py` 只对账外部源日K vs CK 1m 滚动日K，未对比 `snapshot_kline`/实时链路产出与 CK 归档，也未覆盖 5m/15m/60m/日全周期；
- 事件时间 vs 到达时间对齐指标、迟到丢弃计数与端到端延迟 Histogram；
- 全链路「从 Kafka 重建 CK/Redis/告警快照」的演练脚本（当前仅规则广播 earliest 重建与备份恢复演练）。

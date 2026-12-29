-- hq-push-gate ClickHouse 时序与选股宽表全量基线（100% 幂等）
-- 契约来源：docs/architecture/03-data-and-contracts.md
-- 幂等约束：全部对象使用 IF NOT EXISTS；明细与宽表使用 ReplacingMergeTree(ingest_version)。
-- 保留期治理：tick_local=12 个月，kline_local=5 年，stock_daily_indicator=3 年，stock_daily_score=3 年，stock_daily=10 年，stock_snapshot_latest=7 天，alert_event_detail=90 天。

-- 1. 逐笔/快照行情明细（保留 12 个月）
CREATE TABLE IF NOT EXISTS tick_local (
  event_id       String,
  ingest_version UInt64,
  market         LowCardinality(String),
  symbol         LowCardinality(String),
  ts_ms          Int64,
  last_price     Float64,
  open           Float64,
  high           Float64,
  low            Float64,
  pre_close      Float64,
  volume         Float64,
  amount         Float64,
  INDEX idx_tick_ts_ms ts_ms TYPE minmax GRANULARITY 4
) ENGINE = ReplacingMergeTree(ingest_version)
PARTITION BY (market, toYYYYMM(toDateTime(intDiv(ts_ms, 1000))))
ORDER BY (market, symbol, ts_ms, event_id)
TTL toDateTime(intDiv(ts_ms, 1000)) + INTERVAL 12 MONTH;

-- 2. 多周期 K 线明细（保留 5 年）
CREATE TABLE IF NOT EXISTS kline_local (
  event_id       String,
  ingest_version UInt64,
  market         LowCardinality(String),
  symbol         LowCardinality(String),
  period_min     UInt16,
  begin_ts       Int64,
  open           Float64,
  high           Float64,
  low            Float64,
  close          Float64,
  volume         Float64,
  amount         Float64,
  INDEX idx_kline_begin_ts begin_ts TYPE minmax GRANULARITY 4
) ENGINE = ReplacingMergeTree(ingest_version)
PARTITION BY (market, period_min, toYYYYMM(toDateTime(intDiv(begin_ts, 1000))))
ORDER BY (market, symbol, period_min, begin_ts)
TTL toDateTime(intDiv(begin_ts, 1000)) + INTERVAL 5 YEAR;

-- 3. 日级行情宽表（保留 10 年；日频指标规则与回填对账基座）
CREATE TABLE IF NOT EXISTS stock_daily (
  market         LowCardinality(String),
  symbol         LowCardinality(String),
  date           Date,
  open           Float64,
  high           Float64,
  low            Float64,
  close          Float64,
  pre_close      Float64,
  pct_chg        Float64, -- (close - pre_close) / pre_close * 100
  volume         Float64, -- 股
  amount         Float64,
  ingest_version UInt64
) ENGINE = ReplacingMergeTree(ingest_version)
PARTITION BY (market, toYear(date))
ORDER BY (market, symbol, date)
TTL date + INTERVAL 10 YEAR DELETE;

-- 4. 全市场最新快照宽表（每标的一行，支撑低延迟选股扫描，保留 7 天）
CREATE TABLE IF NOT EXISTS stock_snapshot_latest (
  market         LowCardinality(String),
  symbol         LowCardinality(String),
  ts_ms          Int64,
  last_price     Float64,
  open           Float64,
  high           Float64,
  low            Float64,
  pre_close      Float64,
  pct            Float64,
  volume         Float64,
  amount         Float64,
  amplitude      Float64,
  ingest_version UInt64,
  INDEX idx_snap_ts_ms ts_ms TYPE minmax GRANULARITY 4
) ENGINE = ReplacingMergeTree(ingest_version)
PARTITION BY market
ORDER BY (market, symbol)
TTL toDateTime(intDiv(ts_ms, 1000)) + INTERVAL 7 DAY DELETE;

-- 5. 物化视图：tick_local 写入时自动增量更新最新快照宽表（保留 tick_local.ingest_version）
CREATE MATERIALIZED VIEW IF NOT EXISTS mv_tick_to_snapshot_latest
TO stock_snapshot_latest AS
SELECT
  market,
  symbol,
  ts_ms,
  last_price,
  open,
  high,
  low,
  pre_close,
  if(pre_close > 0, (last_price - pre_close) / pre_close * 100.0, 0.0) AS pct,
  volume,
  amount,
  if(pre_close > 0, (high - low) / pre_close * 100.0, 0.0) AS amplitude,
  ingest_version
FROM tick_local;

-- 6. 日频技术指标宽表（保留 3 年；支撑均线/MACD/RSI/量比/N日新高/连涨选股与策略雷达）
CREATE TABLE IF NOT EXISTS stock_daily_indicator (
  market           LowCardinality(String),
  symbol           LowCardinality(String),
  date             Date,
  close            Float64,
  pct_chg          Float64,
  volume           Float64,
  amount           Float64,
  ma5              Float64,
  ma10             Float64,
  ma20             Float64,
  ma60             Float64,
  ma_bull          UInt8,   -- 1: ma5 > ma10 > ma20 且 close >= ma5
  macd_dif         Float64,
  macd_dea         Float64,
  macd_hist        Float64,
  macd_cross       Int8,    -- 1: 金叉, -1: 死叉, 0: 无交叉
  rsi14            Float64,
  vol_ratio_5d     Float64, -- 当日成交量 / 前5日均量
  high_20d         Float64,
  high_60d         Float64,
  is_new_high_20d  UInt8,
  is_new_high_60d  UInt8,
  consec_up_days   UInt16,
  consec_down_days UInt16,
  ingest_version   UInt64
) ENGINE = ReplacingMergeTree(ingest_version)
PARTITION BY (market, toYYYYMM(date))
ORDER BY (market, symbol, date)
TTL date + INTERVAL 3 YEAR DELETE;

-- 7. 日频客观综合评分宽表（保留 3 年；基本面/资金/新闻/行为四维评分与因子明细）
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

-- 8. 告警触发明细归档宽表（保留 90 天；支持告警审计、规则复盘与合规治理）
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

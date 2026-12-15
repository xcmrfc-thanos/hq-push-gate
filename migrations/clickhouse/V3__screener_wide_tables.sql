-- Phase 2 选股宽表与日频技术指标宽表（docs/14 §3 & §4 P2-1）
-- 1. stock_snapshot_latest：全市场 ~5,300 只标的最新快照（每票 1 行），避免选股扫亿级 tick_local
-- 2. mv_tick_to_snapshot_latest：tick_local 写入时自动增量更新最新快照宽表
-- 3. stock_daily_indicator：收盘计算 MA/MACD/RSI/量比/N日新高/连涨天数，支撑技术形态选股与策略雷达

CREATE TABLE IF NOT EXISTS stock_snapshot_latest
(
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
    ingest_version UInt64
)
ENGINE = ReplacingMergeTree(ingest_version)
ORDER BY (market, symbol);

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
    toUInt64(greatest(ts_ms, 0)) AS ingest_version
FROM tick_local;

CREATE TABLE IF NOT EXISTS stock_daily_indicator
(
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
)
ENGINE = ReplacingMergeTree(ingest_version)
PARTITION BY (market, toYYYYMM(date))
ORDER BY (market, symbol, date);

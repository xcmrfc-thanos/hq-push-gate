-- V4 选股宽表保留期治理（ClickHouse）
-- stock_daily_indicator 保留 3 年日频指标，避免无界膨胀
ALTER TABLE stock_daily_indicator
  MODIFY TTL date + INTERVAL 3 YEAR DELETE;

-- stock_daily 保留 10 年日线数据
ALTER TABLE stock_daily
  MODIFY TTL date + INTERVAL 10 YEAR DELETE;

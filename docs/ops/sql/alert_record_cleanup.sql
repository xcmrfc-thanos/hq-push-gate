-- alert_record 终态记录手工清理/索引建议（notify 运行时已按 ALERT_RECORD_RETENTION=72h 自动分批清理，
-- 本 SQL 供运维兜底与 biz-security 迁移评审使用；migrations/ 为 biz-security 范围，不在 runtime 直接改）。
DELETE FROM alert_record
WHERE id IN (
  SELECT id FROM alert_record
  WHERE status IN ('ACKED','EXPIRED') AND trigger_at < NOW() - INTERVAL '72 hours'
  ORDER BY trigger_at
  LIMIT 1000
);

-- 建议迁移（与 notify 清理条件匹配的部分索引，避免大表清理全表扫描；迁移归 biz-security）
-- CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_alert_record_cleanup
--   ON alert_record (trigger_at) WHERE status IN ('ACKED','EXPIRED');

-- app_secret 明文收口核对（notify 已拒绝 legacy plaintext；需 biz-security 回填 v1: 密文后方可投递 webhook）
-- SELECT user_id, left(app_secret, 3) AS prefix FROM api_developer_config WHERE app_secret <> '' AND app_secret NOT LIKE 'v1:%';

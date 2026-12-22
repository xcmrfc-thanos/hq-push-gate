-- V4 安全加固、加密列宽扩容与推送/发件箱性能索引（PostgreSQL 18）

-- 1) api_developer_config.app_secret 扩至 VARCHAR(512)，容纳 AES-256-GCM v1: 密文（>=133 字符）
ALTER TABLE api_developer_config
  ALTER COLUMN app_secret TYPE VARCHAR(512);

-- 2) alert_rule 支持绑定多 Webhook 端点（Wave 2 推送双轨合一，默认 NULL 保持向后兼容）
ALTER TABLE alert_rule
  ADD COLUMN IF NOT EXISTS endpoint_ids_json JSONB NULL;

-- 3) outbox_event 部分索引：匹配 ClaimPending(status='PENDING' / 超时 PROCESSING) 与同聚合顺序检查
CREATE INDEX IF NOT EXISTS idx_outbox_pending_sched
  ON outbox_event (next_retry_at, created_at, id)
  WHERE status = 'PENDING';

CREATE INDEX IF NOT EXISTS idx_outbox_processing_updated
  ON outbox_event (updated_at, id)
  WHERE status = 'PROCESSING';

CREATE INDEX IF NOT EXISTS idx_outbox_agg_open
  ON outbox_event (aggregate_id, created_at, id)
  WHERE status IN ('PENDING', 'PROCESSING');

-- 4) radar_trigger_log 数据保留期清理索引
CREATE INDEX IF NOT EXISTS idx_radar_log_cleanup
  ON radar_trigger_log (triggered_at);

-- 5) alert_cursor 原生序列（避免 alert_cursor_seq 单行更新热点锁；起始值对齐现有表）
CREATE SEQUENCE IF NOT EXISTS alert_record_cursor_seq AS BIGINT START WITH 1 INCREMENT BY 1;
SELECT setval(
  'alert_record_cursor_seq',
  GREATEST(
    COALESCE((SELECT next_cursor_id FROM alert_cursor_seq WHERE id = 1), 1),
    COALESCE((SELECT MAX(cursor_id) + 1 FROM alert_record), 1)
  ),
  false
);

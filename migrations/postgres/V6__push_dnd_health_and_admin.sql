-- V6 订阅推送静默时段（DND）、短窗口聚合合并与端点健康度熔断，以及用户级推送配额
-- PostgreSQL 18：全部使用 IF NOT EXISTS 保证幂等重放安全。

-- 1) user_webhook_endpoint：静默时段、聚合窗口与健康度状态
ALTER TABLE user_webhook_endpoint
  ADD COLUMN IF NOT EXISTS quiet_hours_json TEXT,
  ADD COLUMN IF NOT EXISTS batch_window_sec INTEGER NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS health_status VARCHAR(16) NOT NULL DEFAULT 'healthy',
  ADD COLUMN IF NOT EXISTS consecutive_failures INTEGER NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS last_error_at TIMESTAMPTZ;

-- 2) user_vip：用户级静默时段与每日推送上限（0=不限）
ALTER TABLE user_vip
  ADD COLUMN IF NOT EXISTS quiet_hours_json TEXT,
  ADD COLUMN IF NOT EXISTS daily_push_limit INTEGER NOT NULL DEFAULT 0;

-- 3) 端点健康度查询索引
CREATE INDEX IF NOT EXISTS idx_hook_ep_user_health
  ON user_webhook_endpoint (user_id, health_status);

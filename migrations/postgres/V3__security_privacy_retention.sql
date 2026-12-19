-- V3 安全、隐私与数据生命周期索引（PostgreSQL 18）
-- 来源：docs/13 §四 合规与隐私（alert_record 物理清理、账号数据导出/注销、多管理员 RBAC 查询）。
-- 向后兼容：仅新增幂等索引，不修改既有列/数据，可不停机应用。

-- 1) alert_record 超期行清理（biz-service RetentionScheduler 按 trigger_at 分批 DELETE）
CREATE INDEX IF NOT EXISTS idx_alert_record_cleanup ON alert_record (trigger_at);

-- 2) 开放平台调用计量日志：按时间清理与按 access_key 导出（PrivacyService）
CREATE INDEX IF NOT EXISTS idx_open_usage_log_created ON open_usage_log (created_at);

-- 3) 管理面 RBAC：按 role 查询多个 ADMIN 账号
CREATE INDEX IF NOT EXISTS idx_user_role ON "user" (role);

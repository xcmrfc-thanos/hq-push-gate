-- V5 扩容 user_vip 钉钉/飞书 Webhook 凭据列以容纳 SecretBox v1: 密文（AES-256-GCM 膨胀 + 前缀）
-- 原 VARCHAR(512) 对 "URL|secret|keyword" 加密后的密文存在溢出风险，改为 TEXT 彻底消除截断/失败。
ALTER TABLE user_vip
  ALTER COLUMN dingtalk_webhook TYPE TEXT,
  ALTER COLUMN feishu_webhook TYPE TEXT;

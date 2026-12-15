-- Phase 3 Hooks 开发者平台化（docs/14 §4 Phase 3 P3-1 / P3-2 / P3-3）
-- 1. 多端点管理 user_webhook_endpoint（支持 webhook / feishu / dd / wecom + 自定义变量模板 + 交易时段门控）
-- 2. 扩展 strategy_radar 支持多端点绑定（endpoint_ids_json）与 trading_hours_only
-- 3. 扩展 radar_trigger_log 记录 endpoint_id / endpoint_name 支撑单条投递重放

CREATE TABLE user_webhook_endpoint (
  id                 BIGINT       AUTO_INCREMENT PRIMARY KEY,
  user_id            BIGINT       NOT NULL,
  name               VARCHAR(64)  NOT NULL,
  endpoint_type      VARCHAR(16)  NOT NULL DEFAULT 'webhook' COMMENT 'webhook|feishu|dd|wecom',
  url                VARCHAR(512) NOT NULL,
  secret             VARCHAR(512) NULL COMMENT 'HMAC/机器人加签密钥（SecretBox v1 密文）',
  template_body      TEXT         NULL COMMENT '自定义模板，支持 {{radar_name}}/{{event_type}}/{{count}}/{{symbols_text}}/{{trigger_time}} 等变量',
  trading_hours_only TINYINT      NOT NULL DEFAULT 0 COMMENT '1=仅交易时段推送',
  enabled            TINYINT      NOT NULL DEFAULT 1,
  created_at         DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at         DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  KEY idx_hook_ep_user (user_id, enabled)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

ALTER TABLE strategy_radar
  ADD COLUMN endpoint_ids_json  JSON    NULL COMMENT '绑定的多端点 ID 数组（为空回落 channel_prefer）',
  ADD COLUMN trading_hours_only TINYINT NOT NULL DEFAULT 0 COMMENT '1=仅交易时段自动扫描';

ALTER TABLE radar_trigger_log
  ADD COLUMN endpoint_id   BIGINT      NULL,
  ADD COLUMN endpoint_name VARCHAR(64) NULL;

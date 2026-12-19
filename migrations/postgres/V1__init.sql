-- hq-push-gate 业务库全量基线初始化（PostgreSQL 18，UTF-8）
-- 契约来源：docs/04-数据模型与接口契约.md §3 / docs/03 ADR-043（OLTP MySQL -> PostgreSQL 18）
-- 涵盖全部 21 张业务表（合并原 V1~V13 演进）：
--   JSONB 存结构化条件/载荷，TIMESTAMPTZ 统一带时区时间；主键与引用列统一 UUID DEFAULT uuidv7()（ADR-044）。
--   例外：alert_cursor_seq.id 为单行 SMALLINT 哨兵，next_cursor_id/cursor_id 为 BIGINT 单调补拉游标。

-- 通用 updated_at 自动刷新触发器函数（等价替代原 ON UPDATE CURRENT_TIMESTAMP）
CREATE OR REPLACE FUNCTION set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
  NEW.updated_at = NOW();
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- 1. 市场元数据（Flink 窗口参数来源）
CREATE TABLE IF NOT EXISTS market_dict (
  market        VARCHAR(16)    PRIMARY KEY,
  name          VARCHAR(32)    NOT NULL,
  timezone      VARCHAR(32)    NOT NULL,
  sessions_json JSONB          NOT NULL,
  tick_size     NUMERIC(10, 4) NOT NULL,
  enabled       SMALLINT       NOT NULL DEFAULT 1
);

-- 2. 标的元数据与选股基本面宽表（含 ST/板块/行业/市值/PE/PB/换手率/量比）
CREATE TABLE IF NOT EXISTS symbol_meta (
  market        VARCHAR(16)      NOT NULL,
  symbol        VARCHAR(32)      NOT NULL,
  name          VARCHAR(64)      NOT NULL,
  board         VARCHAR(64)      NULL,
  list_date     DATE             NULL,
  status        SMALLINT         NOT NULL DEFAULT 1,
  is_st         SMALLINT         NOT NULL DEFAULT 0,
  market_board  VARCHAR(16)      NULL,
  industry      VARCHAR(64)      NULL,
  market_cap    DOUBLE PRECISION NULL,
  float_cap     DOUBLE PRECISION NULL,
  pe_ttm        DOUBLE PRECISION NULL,
  pb            DOUBLE PRECISION NULL,
  turnover_rate DOUBLE PRECISION NULL,
  volume_ratio  DOUBLE PRECISION NULL,
  updated_at    TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
  PRIMARY KEY (market, symbol)
);
CREATE INDEX IF NOT EXISTS idx_symbol_meta_filter
  ON symbol_meta (market, status, is_st, market_board, industry);

DROP TRIGGER IF EXISTS trg_symbol_meta_updated_at ON symbol_meta;
CREATE TRIGGER trg_symbol_meta_updated_at
  BEFORE UPDATE ON symbol_meta
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 3. 用户表（PostgreSQL 保留字 user 统一双引号 "user"）
CREATE TABLE IF NOT EXISTS "user" (
  id            UUID PRIMARY KEY DEFAULT uuidv7(),
  username      VARCHAR(64)  NOT NULL UNIQUE,
  password_hash VARCHAR(128) NOT NULL,
  email         VARCHAR(254) NULL UNIQUE,
  phone         VARCHAR(20)  NULL UNIQUE,
  role          VARCHAR(16)  NOT NULL DEFAULT 'USER',
  status        SMALLINT     NOT NULL DEFAULT 1,
  created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- 4. 预警规则表（含订阅糖衣扩展列：channel_prefer / source / subscribe_key）
CREATE TABLE IF NOT EXISTS alert_rule (
  id             UUID PRIMARY KEY DEFAULT uuidv7(),
  user_id        UUID        NOT NULL,
  market         VARCHAR(16) NOT NULL,
  symbol         VARCHAR(32) NOT NULL,
  rule_type      VARCHAR(32) NOT NULL,
  "condition"    JSONB       NOT NULL,
  cooldown_sec   INT         NOT NULL DEFAULT 60,
  status         SMALLINT    NOT NULL DEFAULT 1,
  version        BIGINT      NOT NULL DEFAULT 1,
  channel_prefer VARCHAR(16) NULL,
  source         VARCHAR(8)  NOT NULL DEFAULT 'h5',
  subscribe_key  VARCHAR(64) NULL
);
CREATE INDEX IF NOT EXISTS idx_alert_rule_user ON alert_rule (user_id);
CREATE INDEX IF NOT EXISTS idx_alert_rule_symbol ON alert_rule (market, symbol, status);
CREATE INDEX IF NOT EXISTS idx_alert_rule_source ON alert_rule (source);
CREATE INDEX IF NOT EXISTS idx_alert_rule_subscribe_key ON alert_rule (subscribe_key);

-- 5. 事务发件箱（业务事务与 Kafka rule_bcast 发布的可靠桥接；PG 支持 SKIP LOCKED 多副本扩展）
CREATE TABLE IF NOT EXISTS outbox_event (
  id             UUID PRIMARY KEY DEFAULT uuidv7(),
  aggregate_type VARCHAR(32)  NOT NULL,
  aggregate_id   UUID         NOT NULL,
  event_type     VARCHAR(64)  NOT NULL,
  event_key      VARCHAR(128) NOT NULL UNIQUE,
  payload        JSONB        NOT NULL,
  status         VARCHAR(16)  NOT NULL DEFAULT 'PENDING',
  retry_count    INT          NOT NULL DEFAULT 0,
  next_retry_at  TIMESTAMPTZ  NOT NULL,
  published_at   TIMESTAMPTZ  NULL,
  last_error     VARCHAR(512) NULL,
  created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_outbox_publish ON outbox_event (status, next_retry_at, id);
CREATE INDEX IF NOT EXISTS idx_outbox_cleanup ON outbox_event (status, published_at);

DROP TRIGGER IF EXISTS trg_outbox_event_updated_at ON outbox_event;
CREATE TRIGGER trg_outbox_event_updated_at
  BEFORE UPDATE ON outbox_event
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 6. 用户投递记录（notify 内嵌 alert-inbox 落库表，保留 72h）
CREATE TABLE IF NOT EXISTS alert_record (
  id          UUID PRIMARY KEY DEFAULT uuidv7(),
  delivery_id VARCHAR(160) NOT NULL UNIQUE,
  event_id    VARCHAR(128) NOT NULL,
  rule_id     UUID         NOT NULL,
  user_id     UUID         NOT NULL,
  market      VARCHAR(16)  NOT NULL,
  symbol      VARCHAR(32)  NOT NULL,
  title       VARCHAR(128) NULL,
  trigger_at  TIMESTAMPTZ  NOT NULL,
  status      VARCHAR(16)  NOT NULL DEFAULT 'PENDING',
  cursor_id   BIGINT       NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_alert_record_user_time ON alert_record (user_id, trigger_at);
CREATE INDEX IF NOT EXISTS idx_alert_record_user_cursor ON alert_record (user_id, cursor_id, status);
CREATE INDEX IF NOT EXISTS idx_alert_record_event ON alert_record (event_id);

-- 7. 自选/条件分组
CREATE TABLE IF NOT EXISTS watch_group (
  id          UUID PRIMARY KEY DEFAULT uuidv7(),
  user_id     UUID        NOT NULL,
  name        VARCHAR(64) NOT NULL,
  group_type  SMALLINT    NOT NULL DEFAULT 0,
  "condition" JSONB       NULL
);
CREATE INDEX IF NOT EXISTS idx_watch_group_user ON watch_group (user_id);

-- 8. 自选分组标的
CREATE TABLE IF NOT EXISTS watch_group_item (
  group_id UUID        NOT NULL,
  market   VARCHAR(16) NOT NULL,
  symbol   VARCHAR(32) NOT NULL,
  added_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (group_id, market, symbol)
);

-- 9. 全局单调补拉游标序号表
CREATE TABLE IF NOT EXISTS alert_cursor_seq (
  id             SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  next_cursor_id BIGINT   NOT NULL DEFAULT 1
);
INSERT INTO alert_cursor_seq (id, next_cursor_id) VALUES (1, 1)
ON CONFLICT (id) DO NOTHING;

-- 10. 用户套餐与 IM 机器人绑定
CREATE TABLE IF NOT EXISTS user_vip (
  user_id          UUID         PRIMARY KEY,
  plan_type        VARCHAR(16)  NOT NULL DEFAULT 'free',
  expire_time      TIMESTAMPTZ  NULL,
  h5_max_sub       INT          NOT NULL DEFAULT 5,
  api_max_sub      INT          NOT NULL DEFAULT 20,
  allow_sms        SMALLINT     NOT NULL DEFAULT 0,
  channel_default  VARCHAR(8)   NOT NULL DEFAULT 'email',
  dingtalk_webhook VARCHAR(512) NULL,
  feishu_webhook   VARCHAR(512) NULL,
  updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

DROP TRIGGER IF EXISTS trg_user_vip_updated_at ON user_vip;
CREATE TRIGGER trg_user_vip_updated_at
  BEFORE UPDATE ON user_vip
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 11. 通知发送记录与服务商回执
CREATE TABLE IF NOT EXISTS notify_send_log (
  id              UUID         PRIMARY KEY DEFAULT uuidv7(),
  user_id         UUID         NOT NULL,
  rule_id         UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
  event_id        VARCHAR(128) NOT NULL DEFAULT '',
  channel         VARCHAR(8)   NOT NULL,
  provider        VARCHAR(32)  NOT NULL,
  recipient       VARCHAR(320) NOT NULL DEFAULT '',
  provider_msg_id VARCHAR(128) NULL,
  status          VARCHAR(16)  NOT NULL,
  error           VARCHAR(512) NULL,
  created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_send_log_user_time ON notify_send_log (user_id, created_at);
CREATE INDEX IF NOT EXISTS idx_send_log_event ON notify_send_log (event_id);
CREATE INDEX IF NOT EXISTS idx_send_log_recipient ON notify_send_log (recipient);
CREATE INDEX IF NOT EXISTS idx_send_log_cleanup ON notify_send_log (created_at);

-- 12. 开放平台开发者接入配置
CREATE TABLE IF NOT EXISTS api_developer_config (
  user_id                UUID         PRIMARY KEY,
  access_key             VARCHAR(64)  NOT NULL UNIQUE,
  app_secret             VARCHAR(128) NOT NULL,
  push_mode              VARCHAR(8)   NOT NULL DEFAULT 'ws',
  hook_url               VARCHAR(512) NULL,
  push_subscribe_changed SMALLINT     NOT NULL DEFAULT 0,
  created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- 13. LLM 网关提供商配置（api_key_enc 仅存 AES-256-GCM 密文）
CREATE TABLE IF NOT EXISTS llm_provider (
  id          UUID PRIMARY KEY DEFAULT uuidv7(),
  name        VARCHAR(64)  NOT NULL UNIQUE,
  base_url    VARCHAR(256) NOT NULL,
  api_key_enc VARCHAR(512) NOT NULL,
  extra       VARCHAR(512) NULL,
  enabled     SMALLINT     NOT NULL DEFAULT 1,
  created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

DROP TRIGGER IF EXISTS trg_llm_provider_updated_at ON llm_provider;
CREATE TRIGGER trg_llm_provider_updated_at
  BEFORE UPDATE ON llm_provider
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 14. LLM 模型配置
CREATE TABLE IF NOT EXISTS llm_model (
  id          UUID PRIMARY KEY DEFAULT uuidv7(),
  provider_id UUID         NOT NULL,
  model_id    VARCHAR(128) NOT NULL,
  model_name  VARCHAR(128) NOT NULL,
  model_type  VARCHAR(16)  NOT NULL,
  weight      INT          NOT NULL DEFAULT 1,
  max_tokens  INT          NOT NULL DEFAULT 2048,
  enabled     SMALLINT     NOT NULL DEFAULT 1,
  created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  UNIQUE (provider_id, model_id)
);
CREATE INDEX IF NOT EXISTS idx_llm_model_provider ON llm_model (provider_id);
CREATE INDEX IF NOT EXISTS idx_llm_model_type_enabled ON llm_model (model_type, enabled);

DROP TRIGGER IF EXISTS trg_llm_model_updated_at ON llm_model;
CREATE TRIGGER trg_llm_model_updated_at
  BEFORE UPDATE ON llm_model
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 15. 通知渠道密文配置（mail / sms）
CREATE TABLE IF NOT EXISTS notify_channel (
  id         UUID PRIMARY KEY DEFAULT uuidv7(),
  channel    VARCHAR(8)    NOT NULL,
  name       VARCHAR(64)   NOT NULL,
  config_enc VARCHAR(2048) NOT NULL,
  enabled    SMALLINT      NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
  UNIQUE (channel, name)
);

DROP TRIGGER IF EXISTS trg_notify_channel_updated_at ON notify_channel;
CREATE TRIGGER trg_notify_channel_updated_at
  BEFORE UPDATE ON notify_channel
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 16. 开放平台调用计量日志
CREATE TABLE IF NOT EXISTS open_usage_log (
  id          UUID PRIMARY KEY DEFAULT uuidv7(),
  access_key  VARCHAR(64)  NOT NULL,
  path        VARCHAR(128) NOT NULL,
  status_code INT          NOT NULL,
  latency_ms  INT          NOT NULL,
  created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_open_usage_ak_time ON open_usage_log (access_key, created_at);

-- 17. 管理操作审计日志
CREATE TABLE IF NOT EXISTS admin_audit_log (
  id          UUID PRIMARY KEY DEFAULT uuidv7(),
  operator    VARCHAR(64)  NOT NULL,
  action      VARCHAR(64)  NOT NULL,
  target_type VARCHAR(32)  NOT NULL,
  target_id   VARCHAR(64)  NOT NULL,
  detail      VARCHAR(512) NULL,
  created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_audit_target ON admin_audit_log (target_type, target_id);
CREATE INDEX IF NOT EXISTS idx_audit_created ON admin_audit_log (created_at);

-- 18. AI 选股 few-shot 数据飞轮样本表（PG 18 可无缝扩展 pgvector 向量检索）
CREATE TABLE IF NOT EXISTS fewshot_sample (
  id             UUID PRIMARY KEY DEFAULT uuidv7(),
  question       VARCHAR(500) NOT NULL,
  condition_json JSONB        NULL,
  source         VARCHAR(20)  NOT NULL,
  status         VARCHAR(10)  NOT NULL DEFAULT 'PENDING',
  embedding_ref  VARCHAR(128) NULL,
  hit_count      INT          NOT NULL DEFAULT 0,
  created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_fewshot_status ON fewshot_sample (status, source);
CREATE INDEX IF NOT EXISTS idx_fewshot_question ON fewshot_sample (question);

DROP TRIGGER IF EXISTS trg_fewshot_sample_updated_at ON fewshot_sample;
CREATE TRIGGER trg_fewshot_sample_updated_at
  BEFORE UPDATE ON fewshot_sample
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

INSERT INTO fewshot_sample (question, condition_json, source, status, hit_count)
SELECT v.question, v.condition_json::jsonb, v.source, v.status, v.hit_count
FROM (VALUES
  ('股价大于10元',         '{"type":"PRICE_ABOVE","threshold":10}',                   'seed', 'ACTIVE',   0),
  ('跌到5元以下提醒我',     '{"type":"PRICE_BELOW","threshold":5}',                    'seed', 'ACTIVE',   0),
  ('价格在15到25之间',      '{"type":"PRICE_RANGE","low":15,"high":25}',               'seed', 'ACTIVE',   0),
  ('涨幅超过5%的股票',      '{"type":"PCT_CHANGE","threshold":5}',                     'seed', 'ACTIVE',   0),
  ('今天跌了3个点以上的',   '{"type":"PCT_CHANGE","threshold":3,"direction":"down"}',  'seed', 'ACTIVE',   0),
  ('成交量超过100万股',     '{"type":"VOLUME_ABOVE","threshold":1000000}',             'seed', 'ACTIVE',   0),
  ('帮我查一下明天会涨停的', NULL,                                                     'seed', 'REJECTED', 0),
  ('优质白马股',           NULL,                                                     'seed', 'REJECTED', 0)
) AS v(question, condition_json, source, status, hit_count)
WHERE NOT EXISTS (SELECT 1 FROM fewshot_sample f WHERE f.question = v.question);

-- 19. 策略雷达（动态选股池 Hook 配置与上次命中集）
CREATE TABLE IF NOT EXISTS strategy_radar (
  id                 UUID PRIMARY KEY DEFAULT uuidv7(),
  user_id            UUID        NOT NULL,
  name               VARCHAR(64) NOT NULL,
  market             VARCHAR(16) NOT NULL DEFAULT 'A_SHARE',
  condition_json     JSONB       NOT NULL,
  filters_json       JSONB       NULL,
  sort_by            VARCHAR(32) NOT NULL DEFAULT 'pct_desc',
  interval_sec       INT         NOT NULL DEFAULT 60,
  channel_prefer     VARCHAR(16) NOT NULL DEFAULT 'webhook',
  endpoint_ids_json  JSONB       NULL,
  trading_hours_only SMALLINT    NOT NULL DEFAULT 0,
  cooldown_sec       INT         NOT NULL DEFAULT 300,
  status             SMALLINT    NOT NULL DEFAULT 1,
  last_run_at        TIMESTAMPTZ NULL,
  last_hit_count     INT         NOT NULL DEFAULT 0,
  last_hits_json     JSONB       NULL,
  created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_radar_user ON strategy_radar (user_id, status);
CREATE INDEX IF NOT EXISTS idx_radar_sched ON strategy_radar (status, last_run_at);

DROP TRIGGER IF EXISTS trg_strategy_radar_updated_at ON strategy_radar;
CREATE TRIGGER trg_strategy_radar_updated_at
  BEFORE UPDATE ON strategy_radar
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 20. 策略雷达触发与 Hook 投递日志
CREATE TABLE IF NOT EXISTS radar_trigger_log (
  id            UUID PRIMARY KEY DEFAULT uuidv7(),
  radar_id      UUID         NOT NULL,
  user_id       UUID         NOT NULL,
  event_type    VARCHAR(24)  NOT NULL,
  symbols_json  JSONB        NOT NULL,
  hit_count     INT          NOT NULL DEFAULT 0,
  channel       VARCHAR(16)  NOT NULL,
  endpoint_id   UUID         NULL,
  endpoint_name VARCHAR(64)  NULL,
  delivered     SMALLINT     NOT NULL DEFAULT 0,
  status_code   INT          NULL,
  latency_ms    BIGINT       NULL,
  error_msg     VARCHAR(256) NULL,
  triggered_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_radar_log ON radar_trigger_log (radar_id, triggered_at);
CREATE INDEX IF NOT EXISTS idx_radar_log_user ON radar_trigger_log (user_id, triggered_at);

-- 21. 多端点 Hook 管理（webhook / feishu / dd / wecom + 自定义变量模板 + 交易时段门控）
CREATE TABLE IF NOT EXISTS user_webhook_endpoint (
  id                 UUID PRIMARY KEY DEFAULT uuidv7(),
  user_id            UUID         NOT NULL,
  name               VARCHAR(64)  NOT NULL,
  endpoint_type      VARCHAR(16)  NOT NULL DEFAULT 'webhook',
  url                VARCHAR(512) NOT NULL,
  secret             VARCHAR(512) NULL,
  template_body      TEXT         NULL,
  trading_hours_only SMALLINT     NOT NULL DEFAULT 0,
  enabled            SMALLINT     NOT NULL DEFAULT 1,
  created_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_hook_ep_user ON user_webhook_endpoint (user_id, enabled);

DROP TRIGGER IF EXISTS trg_user_webhook_endpoint_updated_at ON user_webhook_endpoint;
CREATE TRIGGER trg_user_webhook_endpoint_updated_at
  BEFORE UPDATE ON user_webhook_endpoint
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- hq-push-gate 业务库全量基线初始化（PostgreSQL 18，UTF-8，100% 幂等）
-- 契约来源：docs/architecture/03-data-and-contracts.md
-- 涵盖 20 张业务表与全局补拉游标序列 alert_record_cursor_seq：
--   JSONB 存结构化条件/载荷与静默时段配置，TIMESTAMPTZ 统一带时区时间；
--   主键与引用列统一 UUID DEFAULT uuidv7()；cursor_id 为 BIGINT 单调补拉游标。
-- 多端点 Webhook/IM 统一收口至 user_webhook_endpoint，api_developer_config 仅保留 OpenAPI AK/SK 与推送模式配置。

-- 启用三元组模糊检索扩展（支撑 symbol_meta 与 user 模糊搜索）
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- 通用 updated_at 自动刷新触发器函数
CREATE OR REPLACE FUNCTION set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
  NEW.updated_at = NOW();
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- 1. 标的元数据与选股基本面宽表（含 ST/板块/行业/概念/资金流/ROE/市值/PE/PB/换手率/量比）
CREATE TABLE IF NOT EXISTS symbol_meta (
  market          VARCHAR(16)      NOT NULL,
  symbol          VARCHAR(32)      NOT NULL,
  name            VARCHAR(64)      NOT NULL,
  board           VARCHAR(64)      NULL,
  list_date       DATE             NULL,
  status          SMALLINT         NOT NULL DEFAULT 1,
  is_st           BOOLEAN          NOT NULL DEFAULT FALSE,
  market_board    VARCHAR(16)      NULL,
  industry        VARCHAR(64)      NULL,
  concepts        TEXT             NULL,
  main_net_inflow DOUBLE PRECISION NULL,
  main_inflow_pct DOUBLE PRECISION NULL,
  roe             DOUBLE PRECISION NULL,
  market_cap      DOUBLE PRECISION NULL,
  float_cap       DOUBLE PRECISION NULL,
  pe_ttm          DOUBLE PRECISION NULL,
  pb              DOUBLE PRECISION NULL,
  turnover_rate   DOUBLE PRECISION NULL,
  volume_ratio    DOUBLE PRECISION NULL,
  updated_at      TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
  PRIMARY KEY (market, symbol)
);
CREATE INDEX IF NOT EXISTS idx_symbol_meta_filter
  ON symbol_meta (market, status, is_st, market_board, industry);
CREATE INDEX IF NOT EXISTS idx_symbol_meta_fundflow
  ON symbol_meta (market, status, main_net_inflow, roe);
CREATE INDEX IF NOT EXISTS idx_symbol_meta_name_trgm
  ON symbol_meta USING GIN (name gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_symbol_meta_industry_trgm
  ON symbol_meta USING GIN (industry gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_symbol_meta_concepts_trgm
  ON symbol_meta USING GIN (concepts gin_trgm_ops);

DROP TRIGGER IF EXISTS trg_symbol_meta_updated_at ON symbol_meta;
CREATE TRIGGER trg_symbol_meta_updated_at
  BEFORE UPDATE ON symbol_meta
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 2. 用户表（PostgreSQL 保留字 user 统一双引号 "user"）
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
CREATE INDEX IF NOT EXISTS idx_user_role ON "user" (role);
CREATE INDEX IF NOT EXISTS idx_user_created ON "user" (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_user_username_trgm ON "user" USING GIN (username gin_trgm_ops);

-- 3. 预警规则表（含渠道偏好、来源、订阅键与多 Webhook 端点绑定）
CREATE TABLE IF NOT EXISTS alert_rule (
  id                UUID PRIMARY KEY DEFAULT uuidv7(),
  user_id           UUID        NOT NULL,
  market            VARCHAR(16) NOT NULL,
  symbol            VARCHAR(32) NOT NULL,
  rule_type         VARCHAR(32) NOT NULL,
  "condition"       JSONB       NOT NULL,
  cooldown_sec      INT         NOT NULL DEFAULT 60,
  status            SMALLINT    NOT NULL DEFAULT 1,
  version           BIGINT      NOT NULL DEFAULT 1,
  channel_prefer    VARCHAR(16) NULL,
  source            VARCHAR(8)  NOT NULL DEFAULT 'h5',
  subscribe_key     VARCHAR(64) NULL,
  endpoint_ids_json JSONB       NULL
);
CREATE INDEX IF NOT EXISTS idx_alert_rule_symbol ON alert_rule (market, symbol, status);
CREATE INDEX IF NOT EXISTS idx_alert_rule_source ON alert_rule (source);
CREATE INDEX IF NOT EXISTS idx_alert_rule_subscribe_key ON alert_rule (subscribe_key);
CREATE INDEX IF NOT EXISTS idx_alert_rule_user_status_source
  ON alert_rule (user_id, status, source);

-- 4. 事务发件箱（业务事务与 Kafka rule_bcast 发布的可靠桥接；支持 SKIP LOCKED 多副本消费）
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
CREATE INDEX IF NOT EXISTS idx_outbox_cleanup ON outbox_event (status, published_at);
CREATE INDEX IF NOT EXISTS idx_outbox_pending_sched
  ON outbox_event (next_retry_at, created_at, id)
  WHERE status = 'PENDING';
CREATE INDEX IF NOT EXISTS idx_outbox_processing_updated
  ON outbox_event (updated_at, id)
  WHERE status = 'PROCESSING';
CREATE INDEX IF NOT EXISTS idx_outbox_agg_open
  ON outbox_event (aggregate_id, created_at, id)
  WHERE status IN ('PENDING', 'PROCESSING');

DROP TRIGGER IF EXISTS trg_outbox_event_updated_at ON outbox_event;
CREATE TRIGGER trg_outbox_event_updated_at
  BEFORE UPDATE ON outbox_event
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 5. 用户投递记录（notify 告警收件箱落库表，默认保留 72h）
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
CREATE INDEX IF NOT EXISTS idx_alert_record_cleanup ON alert_record (trigger_at);

-- 全局单调补拉游标原生序列（避免单行序号表更新热点锁）
CREATE SEQUENCE IF NOT EXISTS alert_record_cursor_seq AS BIGINT START WITH 1 INCREMENT BY 1;

-- 6. 用户套餐与推送治理策略（静默时段与每日推送上限，0=不限）
CREATE TABLE IF NOT EXISTS user_vip (
  user_id          UUID        PRIMARY KEY,
  plan_type        VARCHAR(16) NOT NULL DEFAULT 'free',
  expire_time      TIMESTAMPTZ NULL,
  h5_max_sub       INT         NOT NULL DEFAULT 5,
  api_max_sub      INT         NOT NULL DEFAULT 20,
  allow_sms        BOOLEAN     NOT NULL DEFAULT FALSE,
  channel_default  VARCHAR(8)  NOT NULL DEFAULT 'email',
  quiet_hours_json JSONB       NULL,
  daily_push_limit INTEGER     NOT NULL DEFAULT 0,
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_user_vip_expire
  ON user_vip (expire_time)
  WHERE plan_type <> 'free' AND expire_time IS NOT NULL;

DROP TRIGGER IF EXISTS trg_user_vip_updated_at ON user_vip;
CREATE TRIGGER trg_user_vip_updated_at
  BEFORE UPDATE ON user_vip
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 7. 通知发送记录与服务商回执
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

-- 8. 开放平台开发者接入配置（app_secret 存 AES-256-GCM v1: 密文；Webhook 端点收口至 user_webhook_endpoint）
CREATE TABLE IF NOT EXISTS api_developer_config (
  user_id                UUID         PRIMARY KEY,
  access_key             VARCHAR(64)  NOT NULL UNIQUE,
  app_secret             VARCHAR(512) NOT NULL,
  push_mode              VARCHAR(8)   NOT NULL DEFAULT 'ws',
  push_subscribe_changed BOOLEAN      NOT NULL DEFAULT FALSE,
  created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- 9. LLM 网关提供商配置（api_key_enc 仅存 AES-256-GCM 密文）
CREATE TABLE IF NOT EXISTS llm_provider (
  id          UUID PRIMARY KEY DEFAULT uuidv7(),
  name        VARCHAR(64)  NOT NULL UNIQUE,
  base_url    VARCHAR(256) NOT NULL,
  api_key_enc VARCHAR(512) NOT NULL,
  extra       VARCHAR(512) NULL,
  enabled     BOOLEAN      NOT NULL DEFAULT TRUE,
  created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

DROP TRIGGER IF EXISTS trg_llm_provider_updated_at ON llm_provider;
CREATE TRIGGER trg_llm_provider_updated_at
  BEFORE UPDATE ON llm_provider
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 10. LLM 模型配置
CREATE TABLE IF NOT EXISTS llm_model (
  id          UUID PRIMARY KEY DEFAULT uuidv7(),
  provider_id UUID         NOT NULL,
  model_id    VARCHAR(128) NOT NULL,
  model_name  VARCHAR(128) NOT NULL,
  model_type  VARCHAR(16)  NOT NULL,
  weight      INT          NOT NULL DEFAULT 1,
  max_tokens  INT          NOT NULL DEFAULT 2048,
  enabled     BOOLEAN      NOT NULL DEFAULT TRUE,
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

-- 11. 通知渠道密文配置（mail / sms）
CREATE TABLE IF NOT EXISTS notify_channel (
  id         UUID PRIMARY KEY DEFAULT uuidv7(),
  channel    VARCHAR(8)    NOT NULL,
  name       VARCHAR(64)   NOT NULL,
  config_enc VARCHAR(2048) NOT NULL,
  enabled    BOOLEAN       NOT NULL DEFAULT FALSE,
  created_at TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
  UNIQUE (channel, name)
);

DROP TRIGGER IF EXISTS trg_notify_channel_updated_at ON notify_channel;
CREATE TRIGGER trg_notify_channel_updated_at
  BEFORE UPDATE ON notify_channel
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 12. 开放平台调用计量日志
CREATE TABLE IF NOT EXISTS open_usage_log (
  id          UUID PRIMARY KEY DEFAULT uuidv7(),
  access_key  VARCHAR(64)  NOT NULL,
  path        VARCHAR(128) NOT NULL,
  status_code INT          NOT NULL,
  latency_ms  INT          NOT NULL,
  created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_open_usage_ak_time ON open_usage_log (access_key, created_at);
CREATE INDEX IF NOT EXISTS idx_open_usage_log_created ON open_usage_log (created_at);

-- 13. 管理操作审计日志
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

-- 14. AI 选股 few-shot 数据飞轮样本表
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
CREATE UNIQUE INDEX IF NOT EXISTS uk_fewshot_question ON fewshot_sample (question);

DROP TRIGGER IF EXISTS trg_fewshot_sample_updated_at ON fewshot_sample;
CREATE TRIGGER trg_fewshot_sample_updated_at
  BEFORE UPDATE ON fewshot_sample
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

INSERT INTO fewshot_sample (question, condition_json, source, status, hit_count)
SELECT v.question, v.condition_json::jsonb, v.source, v.status, v.hit_count
FROM (VALUES
  ('股价大于10元',         '{"type":"PRICE_ABOVE","threshold":10}',                  'seed', 'ACTIVE',   0),
  ('跌到5元以下提醒我',     '{"type":"PRICE_BELOW","threshold":5}',                   'seed', 'ACTIVE',   0),
  ('价格在15到25之间',      '{"type":"PRICE_RANGE","low":15,"high":25}',              'seed', 'ACTIVE',   0),
  ('涨幅超过5%的股票',      '{"type":"PCT_CHANGE","threshold":5}',                    'seed', 'ACTIVE',   0),
  ('今天跌了3个点以上的',   '{"type":"PCT_CHANGE","threshold":3,"direction":"down"}', 'seed', 'ACTIVE',   0),
  ('成交量超过100万股',     '{"type":"VOLUME_ABOVE","threshold":1000000}',            'seed', 'ACTIVE',   0),
  ('帮我查一下明天会涨停的', NULL,                                                    'seed', 'REJECTED', 0),
  ('优质白马股',           NULL,                                                     'seed', 'REJECTED', 0)
) AS v(question, condition_json, source, status, hit_count)
WHERE NOT EXISTS (SELECT 1 FROM fewshot_sample f WHERE f.question = v.question);

-- 15. 策略雷达（动态选股池 Hook 配置、下次调度时间与上次命中集）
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
  trading_hours_only BOOLEAN     NOT NULL DEFAULT TRUE,
  cooldown_sec       INT         NOT NULL DEFAULT 300,
  status             SMALLINT    NOT NULL DEFAULT 1,
  last_run_at        TIMESTAMPTZ NULL,
  next_run_at        TIMESTAMPTZ NULL,
  last_hit_count     INT         NOT NULL DEFAULT 0,
  last_hits_json     JSONB       NULL,
  created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_radar_user ON strategy_radar (user_id, status);
CREATE INDEX IF NOT EXISTS idx_radar_due
  ON strategy_radar (next_run_at ASC NULLS FIRST, id ASC)
  WHERE status = 1;

DROP TRIGGER IF EXISTS trg_strategy_radar_updated_at ON strategy_radar;
CREATE TRIGGER trg_strategy_radar_updated_at
  BEFORE UPDATE ON strategy_radar
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 16. 策略雷达触发与 Hook 投递日志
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
  delivered     BOOLEAN      NOT NULL DEFAULT FALSE,
  status_code   INT          NULL,
  latency_ms    BIGINT       NULL,
  error_msg     VARCHAR(256) NULL,
  triggered_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_radar_log
  ON radar_trigger_log (radar_id, event_type, triggered_at DESC);
CREATE INDEX IF NOT EXISTS idx_radar_log_id ON radar_trigger_log (radar_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_radar_log_user ON radar_trigger_log (user_id, triggered_at);
CREATE INDEX IF NOT EXISTS idx_radar_log_cleanup ON radar_trigger_log (triggered_at);

-- 17. 多端点 Hook 管理（webhook / feishu / dd / wecom + 变量模板 + 静默时段 + 聚合窗口 + 健康度熔断）
CREATE TABLE IF NOT EXISTS user_webhook_endpoint (
  id                   UUID PRIMARY KEY DEFAULT uuidv7(),
  user_id              UUID         NOT NULL,
  name                 VARCHAR(64)  NOT NULL,
  endpoint_type        VARCHAR(16)  NOT NULL DEFAULT 'webhook',
  url                  VARCHAR(512) NOT NULL,
  secret               VARCHAR(512) NULL,
  template_body        TEXT         NULL,
  trading_hours_only   BOOLEAN      NOT NULL DEFAULT FALSE,
  quiet_hours_json     JSONB        NULL,
  batch_window_sec     INTEGER      NOT NULL DEFAULT 0,
  health_status        VARCHAR(16)  NOT NULL DEFAULT 'healthy',
  consecutive_failures INTEGER      NOT NULL DEFAULT 0,
  last_error_at        TIMESTAMPTZ  NULL,
  enabled              BOOLEAN      NOT NULL DEFAULT TRUE,
  created_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_hook_ep_user ON user_webhook_endpoint (user_id, enabled);
CREATE INDEX IF NOT EXISTS idx_hook_ep_user_health ON user_webhook_endpoint (user_id, health_status);

DROP TRIGGER IF EXISTS trg_user_webhook_endpoint_updated_at ON user_webhook_endpoint;
CREATE TRIGGER trg_user_webhook_endpoint_updated_at
  BEFORE UPDATE ON user_webhook_endpoint
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 18. 标的日级资金流与量价热度基表（客观评分资金维输入）
CREATE TABLE IF NOT EXISTS symbol_fundflow_daily (
  market          VARCHAR(16)      NOT NULL,
  symbol          VARCHAR(32)      NOT NULL,
  trade_date      DATE             NOT NULL,
  main_net_inflow DOUBLE PRECISION NULL,
  main_inflow_pct DOUBLE PRECISION NULL,
  turnover_rate   DOUBLE PRECISION NULL,
  volume_ratio    DOUBLE PRECISION NULL,
  updated_at      TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
  PRIMARY KEY (market, symbol, trade_date)
);
CREATE INDEX IF NOT EXISTS idx_fundflow_date
  ON symbol_fundflow_daily (market, trade_date DESC);

DROP TRIGGER IF EXISTS trg_symbol_fundflow_daily_updated_at ON symbol_fundflow_daily;
CREATE TRIGGER trg_symbol_fundflow_daily_updated_at
  BEFORE UPDATE ON symbol_fundflow_daily
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 19. 标的日级事件舆情统计基表（客观评分新闻维输入）
CREATE TABLE IF NOT EXISTS symbol_event_daily (
  market          VARCHAR(16) NOT NULL,
  symbol          VARCHAR(32) NOT NULL,
  trade_date      DATE        NOT NULL,
  event_count     INT         NOT NULL DEFAULT 0,
  positive_count  INT         NOT NULL DEFAULT 0,
  negative_count  INT         NOT NULL DEFAULT 0,
  neutral_count   INT         NOT NULL DEFAULT 0,
  highlights_json JSONB       NOT NULL DEFAULT '[]'::jsonb,
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (market, symbol, trade_date)
);
CREATE INDEX IF NOT EXISTS idx_event_daily_date
  ON symbol_event_daily (market, trade_date DESC);

DROP TRIGGER IF EXISTS trg_symbol_event_daily_updated_at ON symbol_event_daily;
CREATE TRIGGER trg_symbol_event_daily_updated_at
  BEFORE UPDATE ON symbol_event_daily
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 20. 标的最新综合评分结果表（支撑全市场榜单排序与四维因子明细查询）
CREATE TABLE IF NOT EXISTS symbol_score_latest (
  market            VARCHAR(16)      NOT NULL,
  symbol            VARCHAR(32)      NOT NULL,
  score_date        DATE             NOT NULL,
  total_score       DOUBLE PRECISION NOT NULL,
  fundamental_score DOUBLE PRECISION NOT NULL,
  capital_score     DOUBLE PRECISION NOT NULL,
  news_score        DOUBLE PRECISION NOT NULL,
  behavior_score    DOUBLE PRECISION NOT NULL,
  weights_json      JSONB            NOT NULL,
  factors_json      JSONB            NOT NULL,
  updated_at        TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
  PRIMARY KEY (market, symbol)
);
CREATE INDEX IF NOT EXISTS idx_score_latest_rank
  ON symbol_score_latest (market, total_score DESC);

DROP TRIGGER IF EXISTS trg_symbol_score_latest_updated_at ON symbol_score_latest;
CREATE TRIGGER trg_symbol_score_latest_updated_at
  BEFORE UPDATE ON symbol_score_latest
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

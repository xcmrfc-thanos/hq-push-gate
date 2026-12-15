-- Phase 2 选股宽表属性 + 策略雷达动态选股池 Hook（docs/14 §4 Phase 2 P2-1 / P2-3）
-- 1. 扩展 symbol_meta：补齐 ST 标识、上市板块、行业、市值、PE/PB、换手率、量比
-- 2. 新增 strategy_radar（策略雷达配置与上次命中集）+ radar_trigger_log（触发与 Hook 投递日志）

ALTER TABLE symbol_meta
  ADD COLUMN is_st          TINYINT      NOT NULL DEFAULT 0 COMMENT '1=ST/*ST 0=正常',
  ADD COLUMN market_board   VARCHAR(16)  NULL COMMENT 'MAIN/CHINEXT/STAR/BSE',
  ADD COLUMN industry       VARCHAR(64)  NULL COMMENT '所属行业（东财/申万）',
  ADD COLUMN market_cap     DOUBLE       NULL COMMENT '总市值（元）',
  ADD COLUMN float_cap      DOUBLE       NULL COMMENT '流通市值（元）',
  ADD COLUMN pe_ttm         DOUBLE       NULL COMMENT '市盈率(动/TTM)',
  ADD COLUMN pb             DOUBLE       NULL COMMENT '市净率',
  ADD COLUMN turnover_rate  DOUBLE       NULL COMMENT '最新换手率(%)',
  ADD COLUMN volume_ratio   DOUBLE       NULL COMMENT '最新量比',
  ADD KEY idx_meta_filter (market, status, is_st, market_board, industry);

-- 策略雷达：保存选股条件 DSL + 过滤项 + 推送渠道，定期扫描全市场宽表，首次入池/离池触发 Hook
CREATE TABLE strategy_radar (
  id             BIGINT       AUTO_INCREMENT PRIMARY KEY,
  user_id        BIGINT       NOT NULL,
  name           VARCHAR(64)  NOT NULL,
  market         VARCHAR(16)  NOT NULL DEFAULT 'A_SHARE',
  condition_json JSON         NOT NULL COMMENT 'schema v2/v3 条件树',
  filters_json   JSON         NULL     COMMENT '静态/基本面过滤项（exclude_st/boards/industries/pe_max等）',
  sort_by        VARCHAR(32)  NOT NULL DEFAULT 'pct_desc',
  interval_sec   INT          NOT NULL DEFAULT 60,
  channel_prefer VARCHAR(16)  NOT NULL DEFAULT 'webhook' COMMENT 'webhook|feishu|dd|email',
  cooldown_sec   INT          NOT NULL DEFAULT 300,
  status         TINYINT      NOT NULL DEFAULT 1 COMMENT '1启用 0停用',
  last_run_at    DATETIME(3)  NULL,
  last_hit_count INT          NOT NULL DEFAULT 0,
  last_hits_json JSON         NULL     COMMENT '上次命中的 symbol 列表（用于差集检测新入池/离池）',
  created_at     DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at     DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  KEY idx_radar_user (user_id, status),
  KEY idx_radar_sched (status, last_run_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 策略雷达触发与 Hook 投递日志（用于前端排查对端 HTTP 状态码、耗时与错误原因）
CREATE TABLE radar_trigger_log (
  id           BIGINT       AUTO_INCREMENT PRIMARY KEY,
  radar_id     BIGINT       NOT NULL,
  user_id      BIGINT       NOT NULL,
  event_type   VARCHAR(24)  NOT NULL COMMENT 'radar_enter|radar_exit',
  symbols_json JSON         NOT NULL COMMENT '本次入池/离池标的快照数组',
  hit_count    INT          NOT NULL DEFAULT 0,
  channel      VARCHAR(16)  NOT NULL,
  delivered    TINYINT      NOT NULL DEFAULT 0,
  status_code  INT          NULL,
  latency_ms   BIGINT       NULL,
  error_msg    VARCHAR(256) NULL,
  triggered_at DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  KEY idx_radar_log (radar_id, triggered_at),
  KEY idx_radar_log_user (user_id, triggered_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

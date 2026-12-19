-- Doris 告警明细归档表 TTL（docs/13 §四 合规与隐私：Doris 归档表无 TTL）
-- 方案：按 trigger_at 天级动态分区，仅保留近 90 天（dynamic_partition.start=-90, end=3），超期分区自动删除。
-- 注意：Doris 不支持把非分区表原地 ALTER 为动态分区表，需维护窗口内重建 + 回灌 + 原子 RENAME 切换；
--      本文件不参与 scripts/migrate/apply.sh 自动执行，由运维按 docs/ops/compliance-privacy.md 执行。

CREATE TABLE IF NOT EXISTS alert_event_detail_v2 (
  event_id     VARCHAR(128) NOT NULL COMMENT 'r{rule_id}-v{rule_version}-w{trigger_window}',
  trigger_at   DATETIME     NOT NULL,
  rule_id      VARCHAR(36)  NOT NULL,
  rule_version BIGINT       NOT NULL,
  market       VARCHAR(16)  NOT NULL,
  symbol       VARCHAR(32)  NOT NULL,
  title        VARCHAR(128),
  detail_json  TEXT,
  ingest_at    DATETIME DEFAULT CURRENT_TIMESTAMP
) ENGINE = OLAP
UNIQUE KEY (event_id, trigger_at)
COMMENT '告警明细 90 天滚动归档（按天动态分区自动淘汰）'
PARTITION BY RANGE (trigger_at) ()
DISTRIBUTED BY HASH(rule_id) BUCKETS 8
PROPERTIES (
  "replication_num" = "1",
  "dynamic_partition.enable" = "true",
  "dynamic_partition.time_unit" = "DAY",
  "dynamic_partition.start" = "-90",
  "dynamic_partition.end" = "3",
  "dynamic_partition.prefix" = "p",
  "dynamic_partition.buckets" = "8"
);

-- 回灌存量（仅首次迁移执行）
INSERT INTO alert_event_detail_v2
  (event_id, trigger_at, rule_id, rule_version, market, symbol, title, detail_json, ingest_at)
SELECT event_id, trigger_at, rule_id, rule_version, market, symbol, title, detail_json, ingest_at
FROM alert_event_detail;

-- 原子切换（保留旧表待核验后手工 DROP）
ALTER TABLE alert_event_detail RENAME alert_event_detail_legacy;
ALTER TABLE alert_event_detail_v2 RENAME alert_event_detail;
-- 核验行数与最近 90 天查询后执行：DROP TABLE alert_event_detail_legacy;

-- Doris 告警明细 90 天滚动归档基线（100% 幂等）
-- 启用 Doris 时由运维按 docs/ops/security/compliance-privacy.md 执行（不参与 scripts/migrate/apply.sh 自动执行）。
-- 按 trigger_at 天级动态分区自动淘汰超 90 天历史数据。
-- HA 副本说明：单 BE 开发/测试环境默认 replication_num=1；生产高可用集群（>=3 BE 节点）部署时须将 replication_num 调整为 "3"。

CREATE TABLE IF NOT EXISTS alert_event_detail (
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
DISTRIBUTED BY HASH(event_id) BUCKETS 8
PROPERTIES (
  "replication_num" = "1",
  "dynamic_partition.enable" = "true",
  "dynamic_partition.time_unit" = "DAY",
  "dynamic_partition.start" = "-90",
  "dynamic_partition.end" = "3",
  "dynamic_partition.prefix" = "p",
  "dynamic_partition.buckets" = "8"
);

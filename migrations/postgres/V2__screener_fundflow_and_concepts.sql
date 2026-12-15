-- V2 选股数据厚度增强：主力资金流、概念题材与 ROE 基本面维度（PostgreSQL 18）
-- 来源：scripts/backfill/sync_symbol_meta.py（东财 clist 免费字段 f37=ROE / f62=主力净流入 / f103=概念板块 / f184=主力净流入占比）
-- 向后兼容增量迁移：全列可空，旧版本服务无需停机即可平滑升级。

ALTER TABLE symbol_meta
  ADD COLUMN IF NOT EXISTS concepts        TEXT             NULL,
  ADD COLUMN IF NOT EXISTS main_net_inflow DOUBLE PRECISION NULL,
  ADD COLUMN IF NOT EXISTS main_inflow_pct DOUBLE PRECISION NULL,
  ADD COLUMN IF NOT EXISTS roe             DOUBLE PRECISION NULL;

CREATE INDEX IF NOT EXISTS idx_symbol_meta_fundflow
  ON symbol_meta (market, status, main_net_inflow, roe);

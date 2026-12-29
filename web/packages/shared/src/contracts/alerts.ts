// 预警规则、告警推送与 Dry-Run 契约（docs/architecture/03-data-and-contracts.md §6/§7）。
import { joinSymbol } from "../market";

/** WS 告警条目（docs/architecture/03-data-and-contracts.md §7：{deliveryId, eventId, ruleId, symbol, title, detail, ts}） */
export interface AlertPush {
  deliveryId: string;
  eventId: string;
  ruleId: string;
  symbol: string;
  title: string;
  detail: string;
  ts: number;
}

/** 补拉条目（GET /alerts：未 ACK 且未过期的投递，notify -> biz-service 代理） */
export interface AlertRecord {
  delivery_id: string;
  event_id: string;
  rule_id: string;
  market: string;
  symbol: string;
  title: string;
  trigger_at: string;
  cursor_id: number;
}

/** 预警规则（alert_rule） */
export interface AlertRule {
  id?: string;
  market: string;
  symbol: string;
  ruleType: string;
  condition: string; // JSON 字符串，如 {"threshold":12.5}
  cooldownSec: number;
  status: number;
  version?: number;
  channelPrefer?: string;
  endpointIds?: string[];
  endpointIdsJson?: string | null;
  source?: string;
  subscribeKey?: string;
}

/** 规则 Dry-Run 试跑入参（POST /api/v1/rules/dry-run） */
export interface DryRunRuleInput {
  market: string;
  symbol: string;
  ruleType: string;
  condition: string | Record<string, unknown>;
}

/** 规则 Dry-Run 试跑结果（行情快照缺失时数值字段可为 null） */
export interface DryRunRuleResp {
  matched: boolean;
  currentPrice: number | null;
  currentPct: number | null;
  currentVolume: number | null;
  currentAmount: number | null;
  reason: string;
}

/** 规则批量启停响应（POST /api/v1/rules/batch-status） */
export interface BatchToggleRulesResp {
  updated: number;
}

export function alertRecordToPush(r: AlertRecord): AlertPush {
  return {
    deliveryId: r.delivery_id,
    eventId: r.event_id,
    ruleId: r.rule_id,
    symbol: joinSymbol(r.market, r.symbol),
    title: r.title,
    detail: "",
    ts: Date.parse(r.trigger_at),
  };
}

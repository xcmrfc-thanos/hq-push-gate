// REST / WS 契约类型（docs/04 §6/§7，冻结项）。
import { joinSymbol } from "./market";

/** 统一响应信封（docs/04 §6：{code,msg,data}） */
export interface ApiEnvelope<T> {
  code: number;
  msg: string;
  data?: T;
}

/** 行情快照条目（REST /quote/snapshot 返回 Redis hash 字段；symbol 由服务端回填，缺失标的不返回） */
export interface QuoteSnapshot {
  symbol?: string;
  last: string | number;
  pct: string | number;
  vol: string | number;
  amount?: string | number;
  pre_close?: string | number;
  ts: string | number;
}

/** WS 推送条目（docs/04 §7：{symbol,last,pct,vol,ts}） */
export interface QuotePush {
  symbol: string; // "A_SHARE:600000"
  last: number;
  pct: number;
  vol: number;
  ts: number;
}

/** 历史K线条目（REST /quote/kline 返回，docs/04 §6） */
export interface KlineBar {
  t: number; // begin_ts 毫秒
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
  a?: number;
}

/** WS 告警条目（docs/04 §7：{deliveryId,eventId,ruleId,symbol,title,detail,ts}） */
export interface AlertPush {
  deliveryId: string;
  eventId: string;
  ruleId: number;
  symbol: string;
  title: string;
  detail: string;
  ts: number;
}

/** 补拉条目（GET /alerts：未 ACK 且未过期的投递，notify -> biz-service 代理） */
export interface AlertRecord {
  delivery_id: string;
  event_id: string;
  rule_id: number;
  market: string;
  symbol: string;
  title: string;
  trigger_at: string;
  cursor_id: number;
}

/** 预警规则（alert_rule） */
export interface AlertRule {
  id?: number;
  market: string;
  symbol: string;
  ruleType: string;
  condition: string; // JSON 字符串，如 {"threshold":12.5}
  cooldownSec: number;
  status: number;
  version?: number;
}

/** 冻结约定（docs/04 §7） */
export const WS_LIMITS = {
  MAX_SUBS_PER_CONN: 200,
  HEARTBEAT_SEC: 30,
  /** 重连指数退避：1s 起倍增，上限 60s（docs/04 §7-3） */
  RECONNECT_MIN_MS: 1000,
  RECONNECT_MAX_MS: 60000,
  /** 上行帧速率上限（超限服务端直接断连）；客户端 ACK 按其一半限速发送，给 sub/ping 留余量 */
  MAX_CLIENT_FRAMES_PER_SEC: 20,
  /** /quote/snapshot 单次最多标的数（biz-service 校验） */
  MAX_SNAPSHOT_SYMBOLS: 50,
} as const;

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

/**
 * 快照行 -> 推送条目。优先用服务端回填的 symbol；旧版服务端不回填时，
 * 仅当返回条数与请求一致才按下标对齐（缺失标的会被服务端跳过，条数不等时下标必然错位，宁可丢弃）。
 */
export function snapshotRowsToQuotes(market: string, requested: readonly string[], rows: QuoteSnapshot[]): QuotePush[] {
  const aligned = rows.length === requested.length;
  const out: QuotePush[] = [];
  rows.forEach((r, i) => {
    const code = r.symbol ?? (aligned ? requested[i] : undefined);
    if (!code) return;
    out.push({
      symbol: joinSymbol(market, code),
      last: Number(r.last),
      pct: Number(r.pct),
      vol: Number(r.vol),
      ts: Number(r.ts),
    });
  });
  return out;
}

// ---- AI 选股（schema v2，ADR-042；meta 契约 = GET /api/v1/ai/meta，docs/04 §6） ----

export interface AIFieldMeta {
  name: string;
  label: string;
  type: "float" | "enum" | "bool";
  gt?: number;
  le?: number;
  /** ne/ale：非零/绝对值上限口径（PCT_CHANGE threshold: ne=0, ale=100） */
  ne?: number;
  ale?: number;
  values?: string[];
  required?: boolean;
}

export interface AITypeMeta {
  type: string;
  label: string;
  /** 订阅转换目标（VOLUME_ABOVE → INDICATOR/VOLUME，ADR-042 §8） */
  rule_type: string;
  fields: AIFieldMeta[];
}

export interface AIMeta {
  condition_version: number;
  groups: { max_depth: number; max_items: number };
  query_types: AITypeMeta[];
}

export interface AIQueryResp {
  condition: Record<string, unknown>;
  symbols: Array<{ symbol: string; last: number; pct: number; volume: number }>;
  cached?: boolean;
  condition_version: number;
}

// 行情快照、K 线与 WS 推送契约（docs/architecture/03-data-and-contracts.md §6/§7）。
import { joinSymbol } from "../market";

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

/** 标的搜索结果（GET /api/v1/quote/search） */
export interface QuoteSearchItem {
  market?: string;
  symbol: string;
  code?: string;
  name?: string;
}

/** WS 行情推送条目（docs/architecture/03-data-and-contracts.md §7：{symbol, last, pct, vol, ts}） */
export interface QuotePush {
  symbol: string; // "A_SHARE:600000"
  last: number;
  pct: number;
  vol: number;
  ts: number;
}

/** 历史 K 线条目（REST /quote/kline 返回，docs/architecture/03-data-and-contracts.md §6） */
export interface KlineBar {
  t: number; // begin_ts 毫秒
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
  a?: number;
}

/** WS 协议与快照冻结限额（docs/architecture/03-data-and-contracts.md §7） */
export const WS_LIMITS = {
  MAX_SUBS_PER_CONN: 200,
  HEARTBEAT_SEC: 30,
  /** 重连指数退避：1s 起倍增，上限 60s（docs/architecture/03-data-and-contracts.md §7-3） */
  RECONNECT_MIN_MS: 1000,
  RECONNECT_MAX_MS: 60000,
  /** 上行帧速率上限（超限服务端直接断连）；客户端 ACK 按其一半限速发送，给 sub/ping 留余量 */
  MAX_CLIENT_FRAMES_PER_SEC: 20,
  /** /quote/snapshot 单次最多标的数（biz-service 校验） */
  MAX_SNAPSHOT_SYMBOLS: 50,
} as const;

/** 解析服务端回填的 symbol：兼容裸代码（600000）与已带市场前缀（A_SHARE:600000）。 */
function normalizeRowSymbol(market: string, raw: unknown): string | undefined {
  if (typeof raw !== "string") return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  const sep = trimmed.indexOf(":");
  if (sep <= 0) return joinSymbol(market, trimmed);
  const prefix = trimmed.slice(0, sep);
  const code = trimmed.slice(sep + 1).trim();
  if (!code) return undefined;
  return prefix === market ? joinSymbol(market, code) : trimmed;
}

/**
 * 快照行 -> 推送条目：严格依赖服务端回填的 symbol 字段（兼容裸代码与带市场前缀），
 * 缺失或空 symbol 的行直接丢弃，不做位置下标猜测，避免标的错配。
 */
export function snapshotRowsToQuotes(
  market: string,
  _requested: readonly string[],
  rows: readonly QuoteSnapshot[],
): QuotePush[] {
  const out: QuotePush[] = [];
  for (const r of rows) {
    const symbol = normalizeRowSymbol(market, r.symbol);
    if (!symbol) continue;
    out.push({
      symbol,
      last: Number(r.last),
      pct: Number(r.pct),
      vol: Number(r.vol),
      ts: Number(r.ts),
    });
  }
  return out;
}

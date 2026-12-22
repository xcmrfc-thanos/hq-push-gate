import type { QuotePush } from "@hq/shared";

/** 行情自选前端排序键：涨跌幅/成交额均支持升/降序。 */
export type MarketSortKey = "default" | "pct_desc" | "pct_asc" | "amount_desc" | "amount_asc";

export const MARKET_SORT_OPTIONS: ReadonlyArray<{ value: MarketSortKey; label: string }> = [
  { value: "default", label: "默认顺序" },
  { value: "pct_desc", label: "涨跌幅由高到低" },
  { value: "pct_asc", label: "涨跌幅由低到高" },
  { value: "amount_desc", label: "成交额由高到低" },
  { value: "amount_asc", label: "成交额由低到高" },
];

export interface MarketSortableRow {
  key: string;
  quote: QuotePush | undefined;
}

type QuoteWithAmount = QuotePush & { amount?: number };

/**
 * 成交额：优先取行情对象上若存在的 amount，缺失时用 last * vol 估算
 * （WS 推送契约仅含 symbol/last/pct/vol/ts，前端做兜底排序指标）。
 */
export function quoteAmount(quote: QuotePush | undefined): number | undefined {
  if (!quote) return undefined;
  const raw = (quote as QuoteWithAmount).amount;
  if (typeof raw === "number" && Number.isFinite(raw)) return raw;
  if (!Number.isFinite(quote.last) || !Number.isFinite(quote.vol)) return undefined;
  return quote.last * quote.vol;
}

function metric(row: MarketSortableRow, field: "pct" | "amount"): number | undefined {
  const value = field === "pct" ? row.quote?.pct : quoteAmount(row.quote);
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
}

/** 稳定排序：缺值恒排末尾，同值保持原有顺序；default 返回浅拷贝保持原序。 */
export function sortMarketRows<T extends MarketSortableRow>(rows: readonly T[], sortKey: MarketSortKey): T[] {
  if (sortKey === "default") return [...rows];
  const [field, direction] = sortKey.split("_") as ["pct" | "amount", "asc" | "desc"];
  const factor = direction === "asc" ? 1 : -1;
  return rows
    .map((row, index) => ({ row, index }))
    .sort((a, b) => {
      const av = metric(a.row, field);
      const bv = metric(b.row, field);
      if (av === undefined && bv === undefined) return a.index - b.index;
      if (av === undefined) return 1;
      if (bv === undefined) return -1;
      if (av === bv) return a.index - b.index;
      return (av - bv) * factor;
    })
    .map((item) => item.row);
}

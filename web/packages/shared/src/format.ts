// 数值展示格式（表格/列表/图表共用）；所有函数均对 null/undefined/NaN 安全，缺值返回 "—"。

const EMPTY_VALUE = "—";

function isValidNumber(v: number | null | undefined): v is number {
  return typeof v === "number" && Number.isFinite(v);
}

export function fmtPrice(v: number | null | undefined): string {
  if (!isValidNumber(v)) return EMPTY_VALUE;
  return v >= 100 ? v.toFixed(2) : v.toFixed(4);
}

export function fmtVol(v: number | null | undefined): string {
  if (!isValidNumber(v)) return EMPTY_VALUE;
  if (Math.abs(v) >= 1e8) return `${(v / 1e8).toFixed(2)}亿`;
  if (Math.abs(v) >= 1e4) return `${(v / 1e4).toFixed(2)}万`;
  return v.toFixed(0);
}

/** 涨跌幅带符号展示（"+3.20%" / "-1.00%"）；缺值返回 "—" */
export function fmtPct(pct: number | null | undefined): string {
  if (!isValidNumber(pct)) return EMPTY_VALUE;
  return `${pct > 0 ? "+" : ""}${pct.toFixed(2)}%`;
}

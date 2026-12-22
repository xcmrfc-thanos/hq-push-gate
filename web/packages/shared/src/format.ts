// 数值展示格式（表格/列表/图表共用）。

export function fmtPrice(v: number): string {
  return v >= 100 ? v.toFixed(2) : v.toFixed(4);
}

export function fmtVol(v: number): string {
  if (v >= 1e8) return `${(v / 1e8).toFixed(2)}亿`;
  if (v >= 1e4) return `${(v / 1e4).toFixed(2)}万`;
  return v.toFixed(0);
}

/** 涨跌幅带符号展示（"+3.20%" / "-1.00%"） */
export function fmtPct(pct: number): string {
  return `${pct > 0 ? "+" : ""}${pct.toFixed(2)}%`;
}

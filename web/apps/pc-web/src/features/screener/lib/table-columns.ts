import { type AIScreenSymbol, type CondNode, type CsvColumn, fmtVol, rowsToCsv, type ScreenFilters } from "@hq/shared";

/** 结果表动态扩展列（按命中条件/过滤自动展示，也可在列显隐 Popover 中手动勾选）。 */
export type ExtraColumnKey =
  | "pe_ttm"
  | "pb"
  | "market_cap"
  | "turnover_rate"
  | "main_inflow"
  | "roe"
  | "rsi14"
  | "volume_ratio"
  | "consec_up_days"
  | "amplitude";

export interface ExtraColumnDef {
  key: ExtraColumnKey;
  label: string;
  dataIndex: keyof AIScreenSymbol;
  csvKey: keyof AIScreenSymbol;
}

export const EXTRA_COLUMNS: readonly ExtraColumnDef[] = [
  { key: "pe_ttm", label: "PE(TTM)", dataIndex: "pe_ttm", csvKey: "pe_ttm" },
  { key: "pb", label: "PB", dataIndex: "pb", csvKey: "pb" },
  { key: "market_cap", label: "总市值", dataIndex: "market_cap", csvKey: "market_cap" },
  { key: "turnover_rate", label: "换手率", dataIndex: "turnover_rate", csvKey: "turnover_rate" },
  { key: "main_inflow", label: "主力净流入", dataIndex: "main_net_inflow", csvKey: "main_net_inflow" },
  { key: "roe", label: "ROE", dataIndex: "roe", csvKey: "roe" },
  { key: "rsi14", label: "RSI14", dataIndex: "rsi14", csvKey: "rsi14" },
  { key: "volume_ratio", label: "量比", dataIndex: "volume_ratio", csvKey: "volume_ratio" },
  { key: "consec_up_days", label: "连涨", dataIndex: "consec_up_days", csvKey: "consec_up_days" },
  { key: "amplitude", label: "振幅", dataIndex: "amplitude", csvKey: "amplitude" },
];

export const EXTRA_COLUMN_MAP: Record<ExtraColumnKey, ExtraColumnDef> = Object.fromEntries(
  EXTRA_COLUMNS.map((col) => [col.key, col]),
) as Record<ExtraColumnKey, ExtraColumnDef>;

function conditionText(condition: Record<string, unknown> | CondNode | null | undefined): string {
  if (!condition) return "";
  try {
    return JSON.stringify(condition).toUpperCase();
  } catch {
    return "";
  }
}

/** 根据命中的条件与过滤自动推导应展示的扩展列（顺序与 EXTRA_COLUMNS 契约一致）。 */
export function autoVisibleColumnKeys(
  condition: Record<string, unknown> | CondNode | null | undefined,
  filters: ScreenFilters | null | undefined,
): ExtraColumnKey[] {
  const f = filters ?? {};
  const text = conditionText(condition);
  const keys: ExtraColumnKey[] = [];
  if (f.pe_min != null || f.pe_max != null || /"PE|PE_TTM|PE_RANGE|PE_ABOVE|PE_BELOW/.test(text)) {
    keys.push("pe_ttm");
  }
  if (f.pb_max != null || /"PB|PB_ABOVE|PB_BELOW|PB_RANGE/.test(text)) keys.push("pb");
  if (f.market_cap_min != null || f.market_cap_max != null || /MARKET_CAP|MARKETCAP|总市值/.test(text)) {
    keys.push("market_cap");
  }
  if (f.turnover_min != null || /TURNOVER/.test(text)) keys.push("turnover_rate");
  if (f.main_inflow_min != null || f.main_inflow_pct_min != null || /MAIN_INFLOW|MAIN_NET|MAIN_FUND/.test(text)) {
    keys.push("main_inflow");
  }
  if (f.roe_min != null || /ROE/.test(text)) keys.push("roe");
  if (/RSI/.test(text)) keys.push("rsi14");
  if (f.vol_ratio_min != null || /VOL_RATIO|VOLUME_RATIO/.test(text)) keys.push("volume_ratio");
  if (/CONSEC_UP/.test(text)) keys.push("consec_up_days");
  if (/AMPLITUDE/.test(text)) keys.push("amplitude");
  return keys;
}

function fmtSignedVol(value: number): string {
  if (value < 0) return `-${fmtVol(Math.abs(value))}`;
  return fmtVol(value);
}

/** 表格单元格展示文案（缺失显示 —，百分比/金额补单位）。 */
export function formatExtraCell(key: ExtraColumnKey, row: AIScreenSymbol): string {
  if (key === "pe_ttm") return typeof row.pe_ttm === "number" ? row.pe_ttm.toFixed(2) : "—";
  if (key === "pb") return typeof row.pb === "number" ? row.pb.toFixed(2) : "—";
  if (key === "market_cap") return typeof row.market_cap === "number" ? `${fmtVol(row.market_cap)}元` : "—";
  if (key === "turnover_rate") {
    return typeof row.turnover_rate === "number" ? `${row.turnover_rate.toFixed(2)}%` : "—";
  }
  if (key === "main_inflow") {
    return typeof row.main_net_inflow === "number" ? `${fmtSignedVol(row.main_net_inflow)}元` : "—";
  }
  if (key === "roe") return typeof row.roe === "number" ? `${row.roe.toFixed(2)}%` : "—";
  if (key === "rsi14") return typeof row.rsi14 === "number" ? row.rsi14.toFixed(1) : "—";
  if (key === "volume_ratio") {
    return typeof row.volume_ratio === "number" ? row.volume_ratio.toFixed(2) : "—";
  }
  if (key === "consec_up_days") {
    return typeof row.consec_up_days === "number" ? `${row.consec_up_days}天` : "—";
  }
  if (key === "amplitude") return typeof row.amplitude === "number" ? `${row.amplitude.toFixed(2)}%` : "—";
  return "—";
}

/** 结果导出 CSV：固定基础列 + 当前可见扩展列，底层调用 @hq/shared rowsToCsv（防公式注入 + BOM）。 */
export function buildScreenerCsv(rows: readonly AIScreenSymbol[], visibleExtraKeys: readonly ExtraColumnKey[]): string {
  const columns: CsvColumn<AIScreenSymbol>[] = [
    { key: "symbol", label: "代码" },
    { key: "name", label: "名称" },
    { key: "last", label: "最新价" },
    { key: "pct", label: "涨跌幅(%)" },
    { key: "amount", label: "成交额" },
    { key: "volume", label: "成交量" },
    { key: "hit_reason", label: "命中依据" },
  ];
  for (const key of visibleExtraKeys) {
    const def = EXTRA_COLUMN_MAP[key];
    if (!def) continue;
    columns.push({ key: def.csvKey, label: def.label });
  }
  return rowsToCsv(rows, columns);
}

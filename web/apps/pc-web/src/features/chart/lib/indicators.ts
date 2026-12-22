import type { IndicatorCreate } from "klinecharts";

/** 主图均线周期（开关顺序即图例/绘制顺序）。 */
export const MA_PERIODS = [5, 10, 20, 60] as const;
export type MAPeriod = (typeof MA_PERIODS)[number];

export const MA_OPTIONS: readonly { value: MAPeriod; label: string }[] = MA_PERIODS.map((period) => ({
  value: period,
  label: `MA${period}`,
}));

export const DEFAULT_MA_PERIODS: readonly MAPeriod[] = [...MA_PERIODS];

/** 副图指标：成交量 / MACD / RSI（单选切换）。 */
export type SubIndicatorKey = "VOL" | "MACD" | "RSI";

export interface SubIndicatorOption {
  value: SubIndicatorKey;
  label: string;
}

export const SUB_INDICATORS: readonly SubIndicatorOption[] = [
  { value: "VOL", label: "成交量" },
  { value: "MACD", label: "MACD" },
  { value: "RSI", label: "RSI" },
];

export const DEFAULT_SUB_INDICATOR: SubIndicatorKey = "VOL";

/** 主图 pane id（klinecharts v10 常量 PaneIdConstants.CANDLE）。 */
export const MAIN_PANE_ID = "candle_pane";

/** 归一化均线开关：去重、过滤非法周期、始终按 MA5/10/20/60 顺序输出。 */
export function normalizeMAPeriods(selected: readonly (number | string)[]): MAPeriod[] {
  const picked = new Set(selected.map((v) => Number(v)));
  return MA_PERIODS.filter((period) => picked.has(period));
}

export function isSubIndicatorKey(value: unknown): value is SubIndicatorKey {
  return value === "VOL" || value === "MACD" || value === "RSI";
}

/** 构造主图 MA 指标创建参数；未选任何均线返回 null（调用方只移除旧指标）。 */
export function buildMAIndicator(periods: readonly (number | string)[]): IndicatorCreate | null {
  const calcParams = normalizeMAPeriods(periods);
  if (calcParams.length === 0) return null;
  return {
    name: "MA",
    paneId: MAIN_PANE_ID,
    calcParams,
  };
}

/** 构造副图指标创建参数（独立副图 pane）。 */
export function buildSubIndicator(key: SubIndicatorKey): IndicatorCreate {
  return { name: key };
}

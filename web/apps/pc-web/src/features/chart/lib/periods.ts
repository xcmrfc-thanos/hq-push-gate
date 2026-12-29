export type ChartPeriodKey = "1m" | "5m" | "15m" | "30m" | "60m" | "1d";

export interface ChartPeriod {
  key: ChartPeriodKey;
  label: string;
  /** 历史 K 线接口 period 参数（分钟，1d = 1440）与实时聚合桶宽。 */
  minutes: number;
  klinePeriod: { type: "minute" | "day"; span: number };
}

const DEFAULT_PERIOD: ChartPeriod = {
  key: "1m",
  label: "1m",
  minutes: 1,
  klinePeriod: { type: "minute", span: 1 },
};

export const CHART_PERIODS: readonly ChartPeriod[] = [
  DEFAULT_PERIOD,
  { key: "5m", label: "5m", minutes: 5, klinePeriod: { type: "minute", span: 5 } },
  { key: "15m", label: "15m", minutes: 15, klinePeriod: { type: "minute", span: 15 } },
  { key: "30m", label: "30m", minutes: 30, klinePeriod: { type: "minute", span: 30 } },
  { key: "60m", label: "60m", minutes: 60, klinePeriod: { type: "minute", span: 60 } },
  { key: "1d", label: "1d", minutes: 1440, klinePeriod: { type: "day", span: 1 } },
];

export function getChartPeriod(key: ChartPeriodKey): ChartPeriod {
  return CHART_PERIODS.find((p) => p.key === key) ?? DEFAULT_PERIOD;
}

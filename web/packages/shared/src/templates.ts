// 8 套精选选股模板（AI 选股 PC/H5 共用，纯数据无副作用）。
import type { CondNode } from "./condition";
import type { ScreenFilters } from "./contract";

export interface ScreenerTemplate {
  id: string;
  name: string;
  description: string;
  category: string;
  condition: CondNode;
  filters?: ScreenFilters;
  sortBy: string;
}

export const SCREENER_TEMPLATES: readonly ScreenerTemplate[] = [
  {
    id: "trend_volume",
    name: "趋势多头放量",
    description: "均线多头排列且量比放大，捕捉趋势加速标的",
    category: "趋势",
    condition: {
      all: [{ type: "MA_BULL" }, { type: "VOL_RATIO_ABOVE", threshold: 1.5 }],
    },
    sortBy: "vol_ratio_desc",
  },
  {
    id: "oversold_rsi",
    name: "超跌 RSI 企稳",
    description: "RSI14 进入超卖区，寻找超跌反弹机会",
    category: "超跌",
    condition: { type: "RSI_BELOW", threshold: 30 },
    sortBy: "rsi_asc",
  },
  {
    id: "low_valuation_roe",
    name: "低估值高 ROE 蓝筹",
    description: "低市盈率叠加高 ROE 的稳健蓝筹，站上 20 日均线",
    category: "价值",
    condition: { type: "ABOVE_MA", period: 20 },
    filters: { pe_max: 20, roe_min: 15, exclude_st: true },
    sortBy: "roe_desc",
  },
  {
    id: "main_inflow_anomaly",
    name: "主力资金异动",
    description: "主力资金净流入与占比同步放大，跟随资金异动",
    category: "资金",
    condition: { type: "PCT_CHANGE", threshold: 3, direction: "up" },
    filters: { main_inflow_min: 50_000_000, main_inflow_pct_min: 5 },
    sortBy: "main_inflow_desc",
  },
  {
    id: "consec_up_new_high",
    name: "连涨创 20 日新高",
    description: "连续上涨并创 20 日新高，追踪强势突破",
    category: "强势",
    condition: {
      all: [
        { type: "CONSEC_UP", days: 3 },
        { type: "NEW_HIGH", period: 20 },
      ],
    },
    sortBy: "pct_desc",
  },
  {
    id: "ma_bull_macd_golden",
    name: "均线多头+MACD 金叉",
    description: "均线多头排列叠加 MACD 金叉，趋势与动能共振",
    category: "趋势",
    condition: {
      all: [{ type: "MA_BULL" }, { type: "MACD_GOLDEN" }],
    },
    sortBy: "pct_desc",
  },
  {
    id: "volume_break_ma20",
    name: "放量突破 20 日均线",
    description: "放量站上 20 日均线，确认突破有效性",
    category: "突破",
    condition: {
      all: [
        { type: "ABOVE_MA", period: 20 },
        { type: "VOL_RATIO_ABOVE", threshold: 2 },
      ],
    },
    sortBy: "volume_desc",
  },
  {
    id: "limit_up_strong",
    name: "涨停强势股",
    description: "当日封涨停的强势标的，兼容不同板块涨停幅度",
    category: "强势",
    condition: { type: "LIMIT_UP", threshold: 9.8 },
    sortBy: "pct_desc",
  },
];

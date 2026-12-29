// ScreenFilters 标签描述与 JSON 解析（PC/H5 选股与雷达日志共用）。
import type { ScreenFilters } from "./contracts/ai";
import { fmtVol } from "./format";

export const BOARD_LABELS: Readonly<Record<string, string>> = {
  MAIN: "主板",
  CHINEXT: "创业板",
  STAR: "科创板",
  BSE: "北交所",
};

export interface ScreenFilterTag {
  key: keyof ScreenFilters;
  label: string;
}

/** 全量 ScreenFilters → 可展示/可删除的标签列表（Screener 与 Hooks 共用，避免遗漏字段被隐藏）。 */
export function describeScreenFilters(filters: ScreenFilters | null | undefined): ScreenFilterTag[] {
  if (!filters) return [];
  const tags: ScreenFilterTag[] = [];
  if (filters.exclude_st) tags.push({ key: "exclude_st", label: "排除 ST/*ST" });
  if (filters.boards?.length) {
    tags.push({
      key: "boards",
      label: `板块：${filters.boards.map((b) => BOARD_LABELS[b] ?? b).join("/")}`,
    });
  }
  if (filters.industries?.length) {
    tags.push({ key: "industries", label: `行业：${filters.industries.join("/")}` });
  }
  if (filters.concepts?.length) {
    tags.push({ key: "concepts", label: `概念：${filters.concepts.join("/")}` });
  }
  if (filters.pe_min != null) tags.push({ key: "pe_min", label: `PE ≥ ${filters.pe_min}` });
  if (filters.pe_max != null) tags.push({ key: "pe_max", label: `PE ≤ ${filters.pe_max}` });
  if (filters.pb_max != null) tags.push({ key: "pb_max", label: `PB ≤ ${filters.pb_max}` });
  if (filters.market_cap_min != null) {
    tags.push({ key: "market_cap_min", label: `总市值 ≥ ${fmtVol(filters.market_cap_min)}元` });
  }
  if (filters.market_cap_max != null) {
    tags.push({ key: "market_cap_max", label: `总市值 ≤ ${fmtVol(filters.market_cap_max)}元` });
  }
  if (filters.turnover_min != null) {
    tags.push({ key: "turnover_min", label: `换手率 ≥ ${filters.turnover_min}%` });
  }
  if (filters.vol_ratio_min != null) {
    tags.push({ key: "vol_ratio_min", label: `量比 ≥ ${filters.vol_ratio_min}` });
  }
  if (filters.main_inflow_min != null) {
    tags.push({ key: "main_inflow_min", label: `主力净流入 ≥ ${fmtVol(filters.main_inflow_min)}元` });
  }
  if (filters.main_inflow_pct_min != null) {
    tags.push({ key: "main_inflow_pct_min", label: `主力占比 ≥ ${filters.main_inflow_pct_min}%` });
  }
  if (filters.roe_min != null) {
    tags.push({ key: "roe_min", label: `ROE ≥ ${filters.roe_min}%` });
  }
  if (filters.score_total_min != null) {
    tags.push({ key: "score_total_min", label: `综合评分 ≥ ${filters.score_total_min}` });
  }
  if (filters.score_fundamental_min != null) {
    tags.push({ key: "score_fundamental_min", label: `基本面评分 ≥ ${filters.score_fundamental_min}` });
  }
  if (filters.score_capital_min != null) {
    tags.push({ key: "score_capital_min", label: `资金面评分 ≥ ${filters.score_capital_min}` });
  }
  if (filters.score_news_min != null) {
    tags.push({ key: "score_news_min", label: `消息面评分 ≥ ${filters.score_news_min}` });
  }
  if (filters.score_behavior_min != null) {
    tags.push({ key: "score_behavior_min", label: `盘面行为评分 ≥ ${filters.score_behavior_min}` });
  }
  return tags;
}

/** 解析雷达日志里的 filtersJson；非法 JSON 返回 null，绝不抛错阻塞展示。 */
export function parseScreenFilters(filtersJson?: string | null): ScreenFilters | null {
  if (!filtersJson) return null;
  try {
    const parsed: unknown = JSON.parse(filtersJson);
    return typeof parsed === "object" && parsed !== null && !Array.isArray(parsed) ? (parsed as ScreenFilters) : null;
  } catch {
    return null;
  }
}

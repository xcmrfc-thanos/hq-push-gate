import { type AIScreenSymbol, fmtVol } from "@hq/shared";

export interface ResultBadge {
  key: string;
  label: string;
}

/** 选股结果卡片的关键基本面/指标徽章：有值即显，缺失或非法数值不占位。 */
export function describeResultBadges(r: AIScreenSymbol): ResultBadge[] {
  const badges: ResultBadge[] = [];
  if (r.pe_ttm != null && Number.isFinite(r.pe_ttm)) {
    badges.push({ key: "pe_ttm", label: `PE ${r.pe_ttm.toFixed(1)}` });
  }
  if (r.market_cap != null && Number.isFinite(r.market_cap)) {
    badges.push({ key: "market_cap", label: `市值 ${fmtVol(r.market_cap)}元` });
  }
  if (r.main_net_inflow != null && Number.isFinite(r.main_net_inflow)) {
    const v = r.main_net_inflow;
    const sign = v > 0 ? "+" : v < 0 ? "-" : "";
    badges.push({ key: "main_net_inflow", label: `主力净流入 ${sign}${fmtVol(Math.abs(v))}元` });
  }
  if (r.rsi14 != null && Number.isFinite(r.rsi14)) {
    badges.push({ key: "rsi14", label: `RSI14 ${r.rsi14.toFixed(1)}` });
  }
  if (r.consec_up_days != null && Number.isFinite(r.consec_up_days)) {
    badges.push({ key: "consec_up_days", label: `连涨 ${r.consec_up_days} 天` });
  }
  return badges;
}

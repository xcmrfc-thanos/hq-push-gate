// 标的 4 维度客观日频评分契约与纯函数计算工具（严格零荐股合规，PC/H5 共用）。
import type { AISortOption } from "./contracts/ai";

/** 4 个客观统计评分维度 */
export type ScoreDimension = "fundamental" | "capital" | "news" | "behavior";

/** 4 维度自定义权重配置（前端本地自动归一化） */
export interface ScoreWeights {
  fundamental: number;
  capital: number;
  news: number;
  behavior: number;
}

/** 单日评分走势数据点 */
export interface ScoreHistoryPoint {
  trade_date: string;
  total_score: number;
  fundamental_score: number;
  capital_score: number;
  news_score: number;
  behavior_score: number;
}

/** 标的日频 4 维度评分契约 */
export interface SymbolScore {
  market: string;
  symbol: string;
  name?: string;
  trade_date: string;
  total_score: number;
  fundamental_score: number;
  capital_score: number;
  news_score: number;
  behavior_score: number;
  /** 各维度客观统计明细指标（可选） */
  factors?: Record<string, unknown>;
  /** 客观统计摘要说明（可选） */
  summary?: string;
  /** 近 N 日评分走势（单标详情接口可选返回） */
  history?: ScoreHistoryPoint[];
  /** 免责声明（缺省时使用 SCORE_DISCLAIMER） */
  disclaimer?: string;
  updated_at?: string;
}

/** 评分页面与接口强制展示的客观合规免责声明（零指导性话术） */
export const SCORE_DISCLAIMER = "以上统计与评分仅基于公开历史与行情数据客观计算，供自行参考，不构成任何投资建议。";

/** 默认等权 4 维度权重（各占 25%） */
export const DEFAULT_SCORE_WEIGHTS: Readonly<ScoreWeights> = {
  fundamental: 25,
  capital: 25,
  news: 25,
  behavior: 25,
};

/** 5 项评分排序选项（中性客观标签） */
export const SCORE_SORT_OPTIONS: readonly AISortOption[] = [
  { value: "score_total_desc", label: "综合评分由高到低" },
  { value: "score_fundamental_desc", label: "基本面评分由高到低" },
  { value: "score_capital_desc", label: "资金面评分由高到低" },
  { value: "score_news_desc", label: "消息面评分由高到低" },
  { value: "score_behavior_desc", label: "盘面行为评分由高到低" },
];

function safeWeight(value: number): number {
  return Number.isFinite(value) && value > 0 ? value : 0;
}

function safeScore(value: number): number {
  return Number.isFinite(value) ? value : 0;
}

/**
 * 按给定权重计算加权综合评分：
 * - 自动对正有限权重归一化，负值与非有限值视为 0；
 * - 全部权重为 0（或无效）时安全返回 0，不产生 NaN/Infinity；
 * - 结果保留两位小数，消除浮点尾差。
 */
export function computeWeightedScore(
  score: Pick<SymbolScore, "fundamental_score" | "capital_score" | "news_score" | "behavior_score">,
  weights: ScoreWeights,
): number {
  const wf = safeWeight(weights.fundamental);
  const wc = safeWeight(weights.capital);
  const wn = safeWeight(weights.news);
  const wb = safeWeight(weights.behavior);
  const totalWeight = wf + wc + wn + wb;
  if (totalWeight <= 0) return 0;

  const weighted =
    (safeScore(score.fundamental_score) * wf +
      safeScore(score.capital_score) * wc +
      safeScore(score.news_score) * wn +
      safeScore(score.behavior_score) * wb) /
    totalWeight;
  return Math.round(weighted * 100) / 100;
}

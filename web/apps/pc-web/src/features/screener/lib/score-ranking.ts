import {
  type AIScreenSymbol,
  type AISortOption,
  computeWeightedScore,
  DEFAULT_SCORE_WEIGHTS,
  FALLBACK_SORTS,
  SCORE_SORT_OPTIONS,
  type ScoreDimension,
  type ScoreWeights,
} from "@hq/shared";

export const SCREENER_BEHAVIOR_NOTE = "客观历史波动与活跃度特征画像，非涨跌预测";

function isFiniteNum(v: unknown): v is number {
  return typeof v === "number" && Number.isFinite(v);
}

/** 合并服务端 sort_options 与共享 5 项评分排序选项（按 value 去重）。 */
export function mergeScoreSortOptions(options?: readonly AISortOption[]): AISortOption[] {
  const base = options && options.length > 0 ? options : FALLBACK_SORTS;
  const seen = new Set<string>();
  const out: AISortOption[] = [];
  for (const item of [...base, ...SCORE_SORT_OPTIONS]) {
    if (seen.has(item.value)) continue;
    seen.add(item.value);
    out.push(item);
  }
  return out;
}

/** 判断用户是否调节了非等权自定义权重。 */
export function isCustomScoreWeights(weights: ScoreWeights): boolean {
  return (
    weights.fundamental !== DEFAULT_SCORE_WEIGHTS.fundamental ||
    weights.capital !== DEFAULT_SCORE_WEIGHTS.capital ||
    weights.news !== DEFAULT_SCORE_WEIGHTS.news ||
    weights.behavior !== DEFAULT_SCORE_WEIGHTS.behavior
  );
}

/** 将 4 维权重归一化为百分比展示值。 */
export function normalizedWeightShare(weights: ScoreWeights): Record<ScoreDimension, number> {
  const safe = (v: number) => (Number.isFinite(v) && v > 0 ? v : 0);
  const f = safe(weights.fundamental);
  const c = safe(weights.capital);
  const n = safe(weights.news);
  const b = safe(weights.behavior);
  const sum = f + c + n + b;
  if (sum <= 0) return { fundamental: 0, capital: 0, news: 0, behavior: 0 };
  return {
    fundamental: Math.round((f / sum) * 100),
    capital: Math.round((c / sum) * 100),
    news: Math.round((n / sum) * 100),
    behavior: Math.round((b / sum) * 100),
  };
}

/** 计算单行标的的综合参考分（优先使用 4 维分值与用户权重实时加权，否则回退 score_total）。 */
export function rowWeightedScore(row: AIScreenSymbol, weights: ScoreWeights): number | undefined {
  const hasDim =
    isFiniteNum(row.score_fundamental) ||
    isFiniteNum(row.score_capital) ||
    isFiniteNum(row.score_news) ||
    isFiniteNum(row.score_behavior);
  if (hasDim) {
    return computeWeightedScore(
      {
        fundamental_score: isFiniteNum(row.score_fundamental) ? row.score_fundamental : 0,
        capital_score: isFiniteNum(row.score_capital) ? row.score_capital : 0,
        news_score: isFiniteNum(row.score_news) ? row.score_news : 0,
        behavior_score: isFiniteNum(row.score_behavior) ? row.score_behavior : 0,
      },
      weights,
    );
  }
  return isFiniteNum(row.score_total) ? row.score_total : undefined;
}

function stableDescSort(
  rows: readonly AIScreenSymbol[],
  pick: (row: AIScreenSymbol) => number | undefined,
): AIScreenSymbol[] {
  return rows
    .map((row, index) => ({ row, index, val: pick(row) }))
    .sort((a, b) => {
      if (a.val === undefined && b.val === undefined) return a.index - b.index;
      if (a.val === undefined) return 1;
      if (b.val === undefined) return -1;
      if (a.val === b.val) return a.index - b.index;
      return b.val - a.val;
    })
    .map((item) => item.row);
}

/**
 * 客户端即时重排：
 * - 用户调节自定义权重时，立即按 `computeWeightedScore` 降序稳定重排；
 * - 默认等权且选择某项评分排序时，按对应评分维度稳定降序排列；
 * - 默认等权且选择非评分排序时，保持服务端原序。
 */
export function rankScreenerSymbols(
  rows: readonly AIScreenSymbol[],
  weights: ScoreWeights,
  sortBy: string,
): AIScreenSymbol[] {
  if (rows.length <= 1) return [...rows];
  if (isCustomScoreWeights(weights)) {
    return stableDescSort(rows, (r) => rowWeightedScore(r, weights));
  }
  if (sortBy === "score_total_desc") {
    return stableDescSort(rows, (r) => rowWeightedScore(r, weights));
  }
  if (sortBy === "score_fundamental_desc") {
    return stableDescSort(rows, (r) => (isFiniteNum(r.score_fundamental) ? r.score_fundamental : undefined));
  }
  if (sortBy === "score_capital_desc") {
    return stableDescSort(rows, (r) => (isFiniteNum(r.score_capital) ? r.score_capital : undefined));
  }
  if (sortBy === "score_news_desc") {
    return stableDescSort(rows, (r) => (isFiniteNum(r.score_news) ? r.score_news : undefined));
  }
  if (sortBy === "score_behavior_desc") {
    return stableDescSort(rows, (r) => (isFiniteNum(r.score_behavior) ? r.score_behavior : undefined));
  }
  return [...rows];
}

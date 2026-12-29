import { type AIScreenSymbol, DEFAULT_SCORE_WEIGHTS, SCORE_SORT_OPTIONS } from "@hq/shared";
import { describe, expect, it } from "vitest";
import {
  isCustomScoreWeights,
  mergeScoreSortOptions,
  normalizedWeightShare,
  rankScreenerSymbols,
  rowWeightedScore,
} from "./score-ranking";

const ROW_A: AIScreenSymbol = {
  symbol: "600519",
  name: "贵州茅台",
  last: 1688,
  pct: 1.2,
  volume: 1000,
  score_total: 70,
  score_fundamental: 95,
  score_capital: 55,
  score_news: 60,
  score_behavior: 70,
};

const ROW_B: AIScreenSymbol = {
  symbol: "300750",
  name: "宁德时代",
  last: 220,
  pct: 3.5,
  volume: 2000,
  score_total: 72.5,
  score_fundamental: 50,
  score_capital: 95,
  score_news: 70,
  score_behavior: 75,
};

const ROW_NO_SCORE: AIScreenSymbol = {
  symbol: "000001",
  name: "平安银行",
  last: 11,
  pct: 0.5,
  volume: 3000,
};

describe("screener score ranking helpers", () => {
  it("mergeScoreSortOptions 合并 5 项评分排序且去重", () => {
    const merged = mergeScoreSortOptions([
      { value: "pct_desc", label: "涨幅由高到低" },
      { value: "score_total_desc", label: "综合评分由高到低" },
    ]);
    const values = merged.map((o) => o.value);
    for (const opt of SCORE_SORT_OPTIONS) {
      expect(values).toContain(opt.value);
    }
    expect(values.filter((v) => v === "score_total_desc")).toHaveLength(1);
  });

  it("自定义权重触发基于 computeWeightedScore 的客户端即时重排，缺分标的沉底", () => {
    const rows = [ROW_NO_SCORE, ROW_A, ROW_B];

    // 默认等权且非评分排序保持原序
    expect(isCustomScoreWeights(DEFAULT_SCORE_WEIGHTS)).toBe(false);
    expect(rankScreenerSymbols(rows, DEFAULT_SCORE_WEIGHTS, "pct_desc").map((r) => r.symbol)).toEqual([
      "000001",
      "600519",
      "300750",
    ]);

    // 提高基本面权重 -> ROW_A（基本面 95）跃居第一，缺分沉底
    const fundamentalHeavy = { fundamental: 80, capital: 10, news: 5, behavior: 5 };
    expect(isCustomScoreWeights(fundamentalHeavy)).toBe(true);
    expect(rowWeightedScore(ROW_A, fundamentalHeavy)).toBeGreaterThan(rowWeightedScore(ROW_B, fundamentalHeavy) ?? 0);
    expect(rankScreenerSymbols(rows, fundamentalHeavy, "pct_desc").map((r) => r.symbol)).toEqual([
      "600519",
      "300750",
      "000001",
    ]);

    // 提高资金面权重 -> ROW_B（资金面 95）跃居第一
    const capitalHeavy = { fundamental: 5, capital: 85, news: 5, behavior: 5 };
    expect(rankScreenerSymbols(rows, capitalHeavy, "pct_desc").map((r) => r.symbol)).toEqual([
      "300750",
      "600519",
      "000001",
    ]);
  });

  it("normalizedWeightShare 将权重安全归一化为百分比", () => {
    expect(normalizedWeightShare({ fundamental: 50, capital: 50, news: 0, behavior: 0 })).toEqual({
      fundamental: 50,
      capital: 50,
      news: 0,
      behavior: 0,
    });
    expect(normalizedWeightShare({ fundamental: 0, capital: 0, news: 0, behavior: 0 })).toEqual({
      fundamental: 0,
      capital: 0,
      news: 0,
      behavior: 0,
    });
  });
});

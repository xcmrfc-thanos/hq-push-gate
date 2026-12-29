import { describe, expect, it } from "vitest";
import { compactPrevSummary } from "./chat-summary";
import type { AIQueryResp, ScreenSummary } from "./contracts/ai";
import {
  computeWeightedScore,
  DEFAULT_SCORE_WEIGHTS,
  SCORE_DISCLAIMER,
  SCORE_SORT_OPTIONS,
  type SymbolScore,
} from "./score";
import { describeScreenFilters } from "./screen-filters";
import { FALLBACK_SORTS } from "./screener-constants";

const FORBIDDEN_GUIDANCE_WORDS = ["推荐", "买入", "卖出", "必涨", "金股"];

describe("score.ts 客观四维评分契约与纯函数", () => {
  it("免责声明与排序标签严格零荐股合规", () => {
    expect(SCORE_DISCLAIMER).toBe("以上统计与评分仅基于公开历史与行情数据客观计算，供自行参考，不构成任何投资建议。");
    expect(SCORE_SORT_OPTIONS).toHaveLength(5);
    expect(SCORE_SORT_OPTIONS.map((o) => o.value)).toEqual([
      "score_total_desc",
      "score_fundamental_desc",
      "score_capital_desc",
      "score_news_desc",
      "score_behavior_desc",
    ]);
    for (const word of FORBIDDEN_GUIDANCE_WORDS) {
      expect(SCORE_DISCLAIMER).not.toContain(word);
      for (const opt of SCORE_SORT_OPTIONS) {
        expect(opt.label).not.toContain(word);
      }
    }
    for (const opt of SCORE_SORT_OPTIONS) {
      expect(FALLBACK_SORTS.some((f) => f.value === opt.value)).toBe(true);
    }
  });

  it("computeWeightedScore 支持默认等权、任意比例归一化与全零/异常权重安全兜底", () => {
    const sample: Pick<SymbolScore, "fundamental_score" | "capital_score" | "news_score" | "behavior_score"> = {
      fundamental_score: 80,
      capital_score: 60,
      news_score: 70,
      behavior_score: 90,
    };
    expect(DEFAULT_SCORE_WEIGHTS).toEqual({ fundamental: 25, capital: 25, news: 25, behavior: 25 });
    expect(computeWeightedScore(sample, DEFAULT_SCORE_WEIGHTS)).toBe(75);
    // 非百分制权重自动归一化（1:2:0:0 => (80*1 + 60*2)/3 = 66.67）
    expect(computeWeightedScore(sample, { fundamental: 1, capital: 2, news: 0, behavior: 0 })).toBe(66.67);
    // 全零权重安全返回 0（不产生 NaN）
    expect(computeWeightedScore(sample, { fundamental: 0, capital: 0, news: 0, behavior: 0 })).toBe(0);
    // 负权重与非有限值视为 0
    expect(computeWeightedScore(sample, { fundamental: -10, capital: Number.NaN, news: 10, behavior: 10 })).toBe(80);
    expect(
      computeWeightedScore(
        { fundamental_score: Number.NaN, capital_score: 100, news_score: 0, behavior_score: 0 },
        { fundamental: 50, capital: 50, news: 0, behavior: 0 },
      ),
    ).toBe(50);
  });

  it("describeScreenFilters 完整描述 5 项评分阈值过滤", () => {
    const tags = describeScreenFilters({
      score_total_min: 70,
      score_fundamental_min: 65,
      score_capital_min: 60,
      score_news_min: 55,
      score_behavior_min: 50,
    });
    expect(tags).toEqual([
      { key: "score_total_min", label: "综合评分 ≥ 70" },
      { key: "score_fundamental_min", label: "基本面评分 ≥ 65" },
      { key: "score_capital_min", label: "资金面评分 ≥ 60" },
      { key: "score_news_min", label: "消息面评分 ≥ 55" },
      { key: "score_behavior_min", label: "盘面行为评分 ≥ 50" },
    ]);
  });
});

describe("compactPrevSummary 跨端白名单摘要压缩", () => {
  const makeSummary = (overrides: Partial<ScreenSummary> = {}): ScreenSummary => ({
    total: 12,
    avg_pct: 2.3456,
    up_count: 10,
    down_count: 2,
    total_amount: 1e9,
    top_gainer: null,
    top_industries: [
      { name: "白酒", count: 4 },
      { name: "银行", count: 3 },
      { name: "半导体", count: 2 },
      { name: "医药", count: 1 },
    ],
    highlights: ["放量"],
    disclaimer: "客观统计",
    ...overrides,
  });

  it("空结果或缺少 summary 时返回 undefined", () => {
    expect(compactPrevSummary(null)).toBeUndefined();
    expect(compactPrevSummary(undefined)).toBeUndefined();
    expect(compactPrevSummary({ symbols: [] })).toBeUndefined();
  });

  it("截取前 5 只标的与前 3 个热点行业，兼容 board / market_board 并过滤非有限数值", () => {
    const result: Pick<AIQueryResp, "summary" | "symbols"> = {
      summary: makeSummary(),
      symbols: [
        {
          symbol: "600519",
          name: "贵州茅台",
          industry: "白酒",
          board: "MAIN",
          last: 1680,
          pct: 3.12,
          volume: 1000,
          amount: 5e8,
        },
        {
          symbol: "300750",
          name: "宁德时代",
          market_board: "CHINEXT",
          last: Number.NaN,
          pct: Number.POSITIVE_INFINITY,
          volume: 100,
          amount: Number.NaN,
        },
        { symbol: "000001", last: 10, pct: 1, volume: 10 },
        { symbol: "000002", last: 10, pct: 1, volume: 10 },
        { symbol: "000003", last: 10, pct: 1, volume: 10 },
        { symbol: "000004", last: 10, pct: 1, volume: 10 },
      ],
    };

    const compact = compactPrevSummary(result);
    expect(compact).toEqual({
      total: 12,
      avg_pct: 2.35,
      top_industries: [
        { name: "白酒", count: 4 },
        { name: "银行", count: 3 },
        { name: "半导体", count: 2 },
      ],
      symbols: [
        { symbol: "600519", name: "贵州茅台", industry: "白酒", board: "MAIN", pct: 3.12, last: 1680, amount: 5e8 },
        { symbol: "300750", name: "宁德时代", board: "CHINEXT" },
        { symbol: "000001", pct: 1, last: 10 },
        { symbol: "000002", pct: 1, last: 10 },
        { symbol: "000003", pct: 1, last: 10 },
      ],
    });
  });

  it("avg_pct 非有限值时省略 avg_pct 字段", () => {
    const compact = compactPrevSummary({ summary: makeSummary({ avg_pct: Number.NaN }), symbols: [] });
    expect(compact).toEqual({
      total: 12,
      top_industries: [
        { name: "白酒", count: 4 },
        { name: "银行", count: 3 },
        { name: "半导体", count: 2 },
      ],
      symbols: [],
    });
    expect(compact).not.toHaveProperty("avg_pct");
  });
});

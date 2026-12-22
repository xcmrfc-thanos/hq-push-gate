import type { AIQueryResp, ScreenSummary } from "@hq/shared";
import { describe, expect, it } from "vitest";
import { compactSummary, compactSummaryText, describeAssistantReply } from "./chat";

const summary: ScreenSummary = {
  total: 8,
  avg_pct: 2.345,
  up_count: 7,
  down_count: 1,
  total_amount: 100000000,
  top_gainer: { symbol: "600519", name: "贵州茅台", pct: 5.6 },
  top_industries: [{ name: "白酒", count: 2 }],
  highlights: ["平均涨幅 2.35%", "白酒板块领涨"],
  disclaimer: "以上仅为客观统计，不构成投资建议",
};

describe("screener chat helpers", () => {
  it("compactSummaryText 精简为单行展示文本并截断长度", () => {
    const text = compactSummaryText(summary);
    expect(text).toContain("命中8只");
    expect(text).toContain("平均涨跌幅2.35%");
    expect(text).toContain("领涨贵州茅台 5.60%");
    expect(text).not.toContain("不构成投资建议");
    expect(text?.length ?? 0).toBeLessThanOrEqual(240);
    expect(compactSummaryText(null)).toBeUndefined();
    const long = compactSummaryText({ ...summary, highlights: ["x".repeat(500)] });
    expect(long?.length).toBe(240);
  });

  it("compactSummary 组装结构化白名单 prev_summary 且 symbols 仅取前 5 只", () => {
    const rows = Array.from({ length: 7 }, (_, i) => ({
      symbol: `60000${i}`,
      name: `标的${i}`,
      board: "MAIN",
      industry: "白酒",
      last: 10 + i,
      pct: 1.5 + i,
      volume: 100000,
      amount: 1000000 * (i + 1),
      pe_ttm: 18.5,
      roe: 28.4,
      hit_reason: "涨幅达标",
    }));
    const structured = compactSummary({
      summary: {
        ...summary,
        top_industries: [
          { name: "白酒", count: 5 },
          { name: "半导体", count: 4 },
          { name: "医药", count: 3 },
          { name: "第四行业", count: 1 },
        ],
      },
      symbols: rows,
    });
    expect(structured).toMatchObject({
      total: 8,
      avg_pct: 2.35,
      top_industries: [
        { name: "白酒", count: 5 },
        { name: "半导体", count: 4 },
        { name: "医药", count: 3 },
      ],
    });
    expect(structured?.symbols).toHaveLength(5);
    expect(structured?.symbols?.[0]).toEqual({
      symbol: "600000",
      name: "标的0",
      industry: "白酒",
      board: "MAIN",
      pct: 1.5,
      last: 10,
      amount: 1000000,
    });
    expect(structured?.symbols?.[0]).not.toHaveProperty("pe_ttm");
    expect(compactSummary(null)).toBeUndefined();
  });

  it("describeAssistantReply 组合变更、精简汇总与解释", () => {
    const resp = {
      condition: { type: "PCT_CHANGE", threshold: 3 },
      changes: "已去掉 ST",
      explain: "支持多轮增量调整",
      symbols: [],
      summary,
      condition_version: 2,
    } as AIQueryResp;
    const text = describeAssistantReply(resp);
    expect(text).toContain("已去掉 ST");
    expect(text).toContain("命中8只");
    expect(text).toContain("支持多轮增量调整");
    expect(describeAssistantReply({ condition: {}, symbols: [], condition_version: 2 })).toContain("命中 0 只");
  });
});

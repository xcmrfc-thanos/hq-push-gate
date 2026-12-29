import { describe, expect, it } from "vitest";
import { compactPrevSummary } from "./chat-summary";

describe("compactPrevSummary", () => {
  it("无 summary 时返回 undefined", () => {
    expect(compactPrevSummary(null)).toBeUndefined();
    expect(compactPrevSummary(undefined)).toBeUndefined();
    expect(compactPrevSummary({ symbols: [] })).toBeUndefined();
  });

  it("输出结构化白名单对象，symbols 最多 5 只且 top_industries 最多 3 个", () => {
    const symbols = Array.from({ length: 7 }, (_, i) => ({
      symbol: `60000${i}`,
      name: `股票${i}`,
      industry: "银行",
      market_board: "MAIN",
      last: 10 + i,
      pct: i * 0.5,
      volume: 1000,
      amount: 1e8 + i,
    }));
    const out = compactPrevSummary({
      summary: {
        total: 7,
        avg_pct: 1.2345,
        up_count: 5,
        down_count: 2,
        total_amount: 7e8,
        top_gainer: null,
        top_industries: [
          { name: "银行", count: 4 },
          { name: "券商", count: 2 },
          { name: "保险", count: 1 },
          { name: "医药", count: 1 },
        ],
        highlights: [],
        disclaimer: "不构成投资建议",
      },
      symbols,
    });

    expect(out).toBeDefined();
    expect(out?.total).toBe(7);
    expect(out?.avg_pct).toBe(1.23);
    expect(out?.top_industries).toHaveLength(3);
    expect(out?.symbols).toHaveLength(5);
    expect(out?.symbols?.[0]).toEqual({
      symbol: "600000",
      name: "股票0",
      industry: "银行",
      board: "MAIN",
      pct: 0,
      last: 10,
      amount: 1e8,
    });
    expect("volume" in (out?.symbols?.[0] ?? {})).toBe(false);
  });
});

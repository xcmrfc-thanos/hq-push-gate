import type { QuotePush } from "@hq/shared";
import { describe, expect, it } from "vitest";
import { quoteAmount, sortMarketRows } from "./market-sort";

const quote = (symbol: string, last: number, pct: number, vol: number): QuotePush => ({
  symbol,
  last,
  pct,
  vol,
  ts: 1000,
});

describe("market 行情前端排序", () => {
  const rows = [
    { key: "A_SHARE:600000", quote: quote("A_SHARE:600000", 10, 1.5, 100) },
    { key: "A_SHARE:600001", quote: quote("A_SHARE:600001", 20, -0.5, 300) },
    { key: "A_SHARE:600002", quote: quote("A_SHARE:600002", 5, 3.2, 50) },
    { key: "A_SHARE:600003", quote: undefined },
  ];

  it("quoteAmount 优先用显式 amount，缺失时用 last * vol 估算", () => {
    expect(quoteAmount(quote("A_SHARE:600000", 10, 1, 200))).toBe(2000);
    expect(quoteAmount({ ...quote("A_SHARE:600000", 10, 1, 200), amount: 8888 } as QuotePush)).toBe(8888);
    expect(quoteAmount(undefined)).toBeUndefined();
  });

  it("按涨跌幅降序/升序排序，缺值恒排末尾", () => {
    expect(sortMarketRows(rows, "pct_desc").map((r) => r.key)).toEqual([
      "A_SHARE:600002",
      "A_SHARE:600000",
      "A_SHARE:600001",
      "A_SHARE:600003",
    ]);
    expect(sortMarketRows(rows, "pct_asc").map((r) => r.key)).toEqual([
      "A_SHARE:600001",
      "A_SHARE:600000",
      "A_SHARE:600002",
      "A_SHARE:600003",
    ]);
  });

  it("按成交额降序/升序排序，default 保持原序且不修改入参", () => {
    expect(sortMarketRows(rows, "amount_desc").map((r) => r.key)).toEqual([
      "A_SHARE:600001",
      "A_SHARE:600000",
      "A_SHARE:600002",
      "A_SHARE:600003",
    ]);
    expect(sortMarketRows(rows, "amount_asc").map((r) => r.key)).toEqual([
      "A_SHARE:600002",
      "A_SHARE:600000",
      "A_SHARE:600001",
      "A_SHARE:600003",
    ]);
    const original = rows.map((r) => r.key);
    const sorted = sortMarketRows(rows, "default");
    expect(sorted.map((r) => r.key)).toEqual(original);
    expect(sorted).not.toBe(rows);
    expect(rows.map((r) => r.key)).toEqual(original);
  });

  it("相同指标保持稳定顺序，NaN 视为缺值排末尾", () => {
    const stable = [
      { key: "A", quote: quote("A", 10, NaN, 100) },
      { key: "B", quote: quote("B", 10, 2, 100) },
      { key: "C", quote: quote("C", 10, 2, 100) },
    ];
    expect(sortMarketRows(stable, "pct_desc").map((r) => r.key)).toEqual(["B", "C", "A"]);
  });
});

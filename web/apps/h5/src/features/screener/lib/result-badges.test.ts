import { describe, expect, it } from "vitest";
import { describeResultBadges } from "./result-badges";

describe("describeResultBadges", () => {
  it("有值即显关键基本面/指标徽章", () => {
    expect(
      describeResultBadges({
        symbol: "600000",
        last: 10,
        pct: 1,
        volume: 1000,
        pe_ttm: 5.24,
        market_cap: 3.2e11,
        main_net_inflow: 1.2e8,
        rsi14: 56.74,
        consec_up_days: 3,
      }).map((b) => b.label),
    ).toEqual(["PE 5.2", "市值 3200.00亿元", "主力净流入 +1.20亿元", "RSI14 56.7", "连涨 3 天"]);
  });

  it("缺失或非法字段不展示，0 与负数按有值展示", () => {
    expect(
      describeResultBadges({
        symbol: "000001",
        last: 10,
        pct: -1,
        volume: 1000,
        pe_ttm: null,
        market_cap: 5.0e7,
        main_net_inflow: -2.5e7,
        rsi14: Number.NaN,
        consec_up_days: 0,
      }).map((b) => b.label),
    ).toEqual(["市值 5000.00万元", "主力净流入 -2500.00万元", "连涨 0 天"]);
  });
});

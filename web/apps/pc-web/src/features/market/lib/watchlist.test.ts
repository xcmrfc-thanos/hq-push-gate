import { describe, expect, it } from "vitest";
import { addWatchSymbol, createInitialWatchlist, MARKET_DEMO_SYMBOLS, searchItemKey } from "./watchlist";

describe("market watchlist helpers", () => {
  it("每个市场使用各自合法示例标的，不把 A 股代码拼到其它市场", () => {
    expect(MARKET_DEMO_SYMBOLS.A_SHARE[0]).toBe("600000");
    expect(MARKET_DEMO_SYMBOLS.HK[0]).toBe("00700");
    expect(MARKET_DEMO_SYMBOLS.US[0]).toBe("AAPL");
    expect(MARKET_DEMO_SYMBOLS.CRYPTO[0]).toBe("BTC-USDT");
    expect(MARKET_DEMO_SYMBOLS.HK).not.toContain("600000");
    expect(MARKET_DEMO_SYMBOLS.CRYPTO).not.toContain("600000");
  });

  it("搜索结果按代码/名称生成正确市场键", () => {
    expect(searchItemKey({ symbol: "600519", name: "贵州茅台" }, "A_SHARE")).toBe("A_SHARE:600519");
    expect(searchItemKey({ symbol: "", code: "00700", market: "HK", name: "腾讯控股" }, "US")).toBe("HK:00700");
    expect(searchItemKey({ symbol: "HK:00700" }, "A_SHARE")).toBe("HK:00700");
    expect(searchItemKey({ symbol: "" }, "US")).toBe("");
  });

  it("加自选按所属市场去重追加", () => {
    const initial = createInitialWatchlist();
    const added = addWatchSymbol(initial, "HK:09618");
    expect(added.HK).toContain("09618");
    expect(added.HK.length).toBe(initial.HK.length + 1);
    expect(addWatchSymbol(added, "HK:09618")).toBe(added);
    expect(addWatchSymbol(initial, "US:AAPL")).toBe(initial);
    expect(addWatchSymbol(initial, "UNKNOWN:X")).toBe(initial);
  });
});

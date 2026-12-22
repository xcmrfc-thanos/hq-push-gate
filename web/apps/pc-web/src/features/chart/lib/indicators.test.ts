import { describe, expect, it } from "vitest";
import {
  buildMAIndicator,
  buildSubIndicator,
  DEFAULT_MA_PERIODS,
  DEFAULT_SUB_INDICATOR,
  isSubIndicatorKey,
  MA_OPTIONS,
  MAIN_PANE_ID,
  normalizeMAPeriods,
  SUB_INDICATORS,
} from "./indicators";

describe("chart indicators", () => {
  it("提供 MA5/MA10/MA20/MA60 主图均线开关及默认全开", () => {
    expect(MA_OPTIONS.map((o) => o.label)).toEqual(["MA5", "MA10", "MA20", "MA60"]);
    expect(DEFAULT_MA_PERIODS).toEqual([5, 10, 20, 60]);
  });

  it("均线归一化：去重、过滤非法值、保持固定顺序", () => {
    expect(normalizeMAPeriods([60, "5", 10, 10, 999, -1])).toEqual([5, 10, 60]);
    expect(normalizeMAPeriods([])).toEqual([]);
  });

  it("构造主图 MA 指标：挂在 candle_pane，全部关闭返回 null", () => {
    expect(buildMAIndicator([60, 5, 20])).toEqual({
      name: "MA",
      paneId: MAIN_PANE_ID,
      calcParams: [5, 20, 60],
    });
    expect(buildMAIndicator([])).toBeNull();
  });

  it("副图指标选项为 成交量 / MACD / RSI 且可校验键名", () => {
    expect(SUB_INDICATORS.map((o) => o.value)).toEqual(["VOL", "MACD", "RSI"]);
    expect(SUB_INDICATORS.map((o) => o.label)).toEqual(["成交量", "MACD", "RSI"]);
    expect(DEFAULT_SUB_INDICATOR).toBe("VOL");
    expect(buildSubIndicator("MACD")).toEqual({ name: "MACD" });
    expect(isSubIndicatorKey("RSI")).toBe(true);
    expect(isSubIndicatorKey("KDJ")).toBe(false);
  });
});

import { describe, expect, it } from "vitest";
import { CHART_PERIODS, getChartPeriod } from "./periods";

describe("chart periods", () => {
  it("提供 1m/5m/15m/30m/60m/1d 全部周期及接口/图表映射", () => {
    expect(CHART_PERIODS.map((p) => p.key)).toEqual(["1m", "5m", "15m", "30m", "60m", "1d"]);
    expect(CHART_PERIODS.map((p) => p.minutes)).toEqual([1, 5, 15, 30, 60, 1440]);
    expect(getChartPeriod("5m")).toMatchObject({ minutes: 5, klinePeriod: { type: "minute", span: 5 } });
    expect(getChartPeriod("1d")).toMatchObject({ minutes: 1440, klinePeriod: { type: "day", span: 1 } });
  });

  it("未知周期回落到 1m", () => {
    expect(getChartPeriod("bad" as never).key).toBe("1m");
  });
});

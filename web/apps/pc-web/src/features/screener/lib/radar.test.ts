import { describe, expect, it } from "vitest";
import { filterEnabledEndpoints, tradingHoursHint } from "./radar";

describe("screener radar helpers", () => {
  it("按选中市场动态生成交易时段提示，不再硬编码 A 股文案", () => {
    expect(tradingHoursHint("A_SHARE")).toBe("仅在A股交易时段自动扫描");
    expect(tradingHoursHint("HK")).toBe("仅在港股交易时段自动扫描");
    expect(tradingHoursHint("US")).toBe("仅在美股交易时段自动扫描");
    expect(tradingHoursHint("CRYPTO")).toContain("7×24");
  });

  it("过滤 enabled === false 的已禁用端点，保留启用与未显式禁用端点", () => {
    const endpoints = [
      {
        id: "e1",
        name: "启用",
        endpointType: "webhook",
        url: "https://a.test",
        secretMasked: "",
        templateBody: "",
        tradingHoursOnly: false,
        enabled: true,
      },
      {
        id: "e2",
        name: "禁用",
        endpointType: "feishu",
        url: "https://b.test",
        secretMasked: "",
        templateBody: "",
        tradingHoursOnly: false,
        enabled: false,
      },
      {
        id: "e3",
        name: "默认",
        endpointType: "dd",
        url: "https://c.test",
        secretMasked: "",
        templateBody: "",
        tradingHoursOnly: false,
        enabled: true,
      },
    ] as const;
    expect(filterEnabledEndpoints(endpoints).map((ep) => ep.id)).toEqual(["e1", "e3"]);
    expect(filterEnabledEndpoints(undefined)).toEqual([]);
  });
});

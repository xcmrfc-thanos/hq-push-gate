import { describe, expect, it } from "vitest";
import { describeScreenFilters, parseScreenFilters } from "./screen-filters";

describe("describeScreenFilters", () => {
  it("覆盖全部 ScreenFilters 字段（含 pe_min/市场最小市值/量比等易漏字段）", () => {
    const tags = describeScreenFilters({
      exclude_st: true,
      boards: ["MAIN", "CHINEXT"],
      industries: ["白酒"],
      concepts: ["算力"],
      pe_min: 5,
      pe_max: 30,
      pb_max: 3,
      market_cap_min: 10_000_000_000,
      market_cap_max: 500_000_000_000,
      turnover_min: 2.5,
      vol_ratio_min: 1.8,
      main_inflow_min: 1_000_000,
      main_inflow_pct_min: 5,
      roe_min: 12,
    });
    const labels = tags.map((t) => t.label);
    expect(tags.map((t) => t.key)).toEqual([
      "exclude_st",
      "boards",
      "industries",
      "concepts",
      "pe_min",
      "pe_max",
      "pb_max",
      "market_cap_min",
      "market_cap_max",
      "turnover_min",
      "vol_ratio_min",
      "main_inflow_min",
      "main_inflow_pct_min",
      "roe_min",
    ]);
    expect(labels).toContain("排除 ST/*ST");
    expect(labels).toContain("板块：主板/创业板");
    expect(labels).toContain("PE ≥ 5");
    expect(labels).toContain("PB ≤ 3");
    expect(labels.some((l) => l.startsWith("总市值 ≥ "))).toBe(true);
    expect(labels).toContain("量比 ≥ 1.8");
    expect(labels).toContain("ROE ≥ 12%");
  });

  it("空过滤返回空数组；数值 0 不被误判为缺失", () => {
    expect(describeScreenFilters({})).toEqual([]);
    expect(describeScreenFilters(null)).toEqual([]);
    const labels = describeScreenFilters({ pe_min: 0, market_cap_min: 0 }).map((t) => t.label);
    expect(labels).toEqual(["PE ≥ 0", "总市值 ≥ 0元"]);
  });

  it("parseScreenFilters 对非法 JSON / 非对象安全返回 null", () => {
    expect(parseScreenFilters(undefined)).toBeNull();
    expect(parseScreenFilters("{bad")).toBeNull();
    expect(parseScreenFilters("null")).toBeNull();
    expect(parseScreenFilters("[]")).not.toBeNull();
  });
});

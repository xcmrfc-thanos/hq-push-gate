import { describe, expect, it } from "vitest";
import { describeScreenFilters } from "./screen-filters";

describe("describeScreenFilters", () => {
  it("列出全部已叠加过滤条件并标注中文标签", () => {
    const tags = describeScreenFilters({
      exclude_st: true,
      boards: ["MAIN", "CHINEXT"],
      pe_min: 5,
      pe_max: 30,
      pb_max: 3,
      turnover_min: 2,
      roe_min: 10,
      main_inflow_min: 1e8,
      concepts: ["AI", "算力"],
    });
    expect(tags.map((t) => t.label)).toEqual([
      "排除 ST/*ST",
      "板块：主板/创业板",
      "概念：AI/算力",
      "PE ≥ 5",
      "PE ≤ 30",
      "PB ≤ 3",
      "换手率 ≥ 2%",
      "主力净流入 ≥ 1.00亿元",
      "ROE ≥ 10%",
    ]);
    expect(tags.map((t) => t.key)).toContain("exclude_st");
  });

  it("空过滤器返回空列表", () => {
    expect(describeScreenFilters(undefined)).toEqual([]);
    expect(describeScreenFilters({})).toEqual([]);
  });
});

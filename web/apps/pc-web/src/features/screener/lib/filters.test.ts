import { describe, expect, it } from "vitest";
import { countActiveFilters, normalizeTagValues, setFilter, splitTagText } from "./filters";

describe("screener filters helpers", () => {
  it("setFilter 稀疏归一：false/空串/空数组从 filters 移除", () => {
    const base = { exclude_st: true, boards: ["MAIN"], pe_max: 20 };
    expect(setFilter(base, "exclude_st", false)).toEqual({ boards: ["MAIN"], pe_max: 20 });
    expect(setFilter(base, "boards", [])).toEqual({ exclude_st: true, pe_max: 20 });
    expect(setFilter(base, "pe_max", null)).toEqual({ exclude_st: true, boards: ["MAIN"] });
    expect(setFilter(base, "pe_min", 5)).toEqual({
      exclude_st: true,
      boards: ["MAIN"],
      pe_max: 20,
      pe_min: 5,
    });
  });

  it("数组字段去空白去重，保持输入顺序", () => {
    expect(setFilter({}, "industries", ["  白酒 ", "医药", "白酒", ""])).toEqual({
      industries: ["白酒", "医药"],
    });
    expect(normalizeTagValues(["a", " a ", "b"])).toEqual(["a", "b"]);
    expect(splitTagText("人工智能，算力 半导体,人工智能")).toEqual(["人工智能", "算力", "半导体"]);
  });

  it("统计生效过滤字段数量忽略假值与空数组", () => {
    expect(countActiveFilters({})).toBe(0);
    expect(countActiveFilters({ exclude_st: false, boards: [], pe_min: 0, pb_max: 3 })).toBe(2);
  });
});

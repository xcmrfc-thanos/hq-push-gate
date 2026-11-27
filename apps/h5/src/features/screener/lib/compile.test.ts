import type { AITypeMeta } from "@hq/shared";
import { describe, expect, it } from "vitest";
import { compileDrafts } from "./compile";

const pct: AITypeMeta = {
  type: "PCT_CHANGE",
  label: "涨跌幅",
  rule_type: "PCT_CHANGE",
  fields: [
    { name: "threshold", label: "阈值", type: "float" },
    { name: "direction", label: "方向", type: "enum", values: ["up", "down", "both"] },
    { name: "limit", label: "涨跌停", type: "bool" },
  ],
};

describe("compileDrafts", () => {
  it("单行编译为叶子，数值字符串转 number，空值省略", () => {
    expect(compileDrafts([{ meta: pct, values: { threshold: "5", direction: "up", limit: false } }], "all")).toEqual({
      type: "PCT_CHANGE",
      threshold: 5,
      direction: "up",
    });
  });

  it("多行按 joiner 组合，空草稿返回 null", () => {
    const a = { meta: pct, values: { threshold: "1" } };
    expect(compileDrafts([a, a], "any")).toEqual({
      any: [
        { type: "PCT_CHANGE", threshold: 1 },
        { type: "PCT_CHANGE", threshold: 1 },
      ],
    });
    expect(compileDrafts([], "all")).toBeNull();
  });
});

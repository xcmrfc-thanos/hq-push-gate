import { describe, expect, it } from "vitest";
import { conditionToRuleInput, describeCondition, validateCondition } from "./condition";
import type { AIMeta } from "./contract";
import { snapshotRowsToQuotes } from "./contract";

const meta: AIMeta = {
  condition_version: 2,
  groups: { max_depth: 2, max_items: 3 },
  query_types: [
    {
      type: "PCT_CHANGE",
      label: "涨跌幅",
      rule_type: "PCT_CHANGE",
      fields: [
        { name: "threshold", label: "阈值", type: "float", ne: 0, ale: 100 },
        { name: "direction", label: "方向", type: "enum", values: ["up", "down", "both"] },
      ],
    },
    {
      type: "VOLUME_ABOVE",
      label: "成交量",
      rule_type: "INDICATOR",
      fields: [{ name: "threshold", label: "阈值", type: "float", gt: 0 }],
    },
  ],
};

describe("validateCondition", () => {
  it("通过合法叶子", () => {
    expect(validateCondition({ type: "PCT_CHANGE", threshold: 5, direction: "up" }, meta)).toEqual([]);
  });

  it("报告数值缺失、越界与非法枚举", () => {
    expect(validateCondition({ type: "PCT_CHANGE" }, meta)).toEqual(["涨跌幅/阈值: 数值必填"]);
    expect(validateCondition({ type: "PCT_CHANGE", threshold: 101 }, meta)).toEqual(["涨跌幅/阈值: 绝对值需 ≤ 100"]);
    expect(validateCondition({ type: "PCT_CHANGE", threshold: 1, direction: "x" }, meta)).toEqual([
      "涨跌幅/方向: 取值非法",
    ]);
  });

  it("按 meta.groups 限制组合深度与条数", () => {
    const leaf = { type: "VOLUME_ABOVE", threshold: 1 };
    expect(validateCondition({ all: [leaf, leaf, leaf, leaf] }, meta)).toContain("单组最多 3 个条件");
    expect(validateCondition({ all: [{ any: [{ all: [leaf] }] }] }, meta)).toContain("组合嵌套超过 2 层");
    expect(validateCondition({ any: [] }, meta)).toContain("组合条件不能为空");
  });
});

describe("conditionToRuleInput", () => {
  it("VOLUME_ABOVE 映射为 INDICATOR/VOLUME", () => {
    const r = conditionToRuleInput({ type: "VOLUME_ABOVE", threshold: 1000 }, "A_SHARE", "600000");
    expect(r).toEqual({
      ok: true,
      rule: {
        market: "A_SHARE",
        symbol: "600000",
        ruleType: "INDICATOR",
        condition: JSON.stringify({ indicator: "VOLUME", op: ">", value: 1000 }),
        cooldownSec: 60,
        status: 1,
      },
    });
  });

  it("组合条件不可订阅", () => {
    expect(conditionToRuleInput({ all: [] }, "A_SHARE", "600000").ok).toBe(false);
  });
});

describe("describeCondition", () => {
  it("组合条件中文化，坏 JSON 原样返回", () => {
    expect(
      describeCondition({
        all: [
          { type: "PCT_CHANGE", threshold: 3, direction: "up" },
          { type: "PRICE_BELOW", threshold: 9 },
        ],
      }),
    ).toBe("涨幅 ≥ 3% 且 价格 < 9 元");
    expect(describeCondition("{bad")).toBe("{bad");
  });
});

describe("snapshotRowsToQuotes", () => {
  const row = (symbol: string | undefined, last: number) => ({ symbol, last, pct: 0, vol: 0, ts: 1 });

  it("优先按服务端回填的 symbol 对齐", () => {
    const quotes = snapshotRowsToQuotes("A_SHARE", ["600000", "600001"], [row("600001", 2)]);
    expect(quotes).toEqual([{ symbol: "A_SHARE:600001", last: 2, pct: 0, vol: 0, ts: 1 }]);
  });

  it("无 symbol 且条数不等时宁可丢弃，不按下标错位", () => {
    expect(snapshotRowsToQuotes("A_SHARE", ["600000", "600001"], [row(undefined, 2)])).toEqual([]);
    expect(snapshotRowsToQuotes("A_SHARE", ["600000"], [row(undefined, 2)])[0]?.symbol).toBe("A_SHARE:600000");
  });
});

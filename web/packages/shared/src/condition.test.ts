import { describe, expect, it } from "vitest";
import {
  conditionToRuleInput,
  describeCondition,
  describeRule,
  RULE_TYPE_LABELS,
  ruleTypeLabel,
  validateCondition,
} from "./condition";
import type { AIMeta } from "./contract";
import { snapshotRowsToQuotes } from "./contract";
import { fmtPct, fmtPrice, fmtVol } from "./format";
import { formatSymbolLabel, normalizeSymbolKey, stripMarketPrefix } from "./market";
import { BOARD_LABELS, describeScreenFilters, parseScreenFilters } from "./screen-filters";
import { CHANNEL_OPTIONS, FALLBACK_SORTS, INTERVAL_OPTIONS, QUICK_PROMPTS } from "./screener-constants";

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
    {
      type: "CONSEC_UP",
      label: "连续上涨天数",
      rule_type: "",
      scope: "daily",
      fields: [{ name: "days", label: "连涨天数", type: "float", ge: 2, le: 20 }],
    },
    {
      type: "LIMIT_UP",
      label: "涨停",
      rule_type: "INDICATOR",
      scope: "realtime",
      fields: [{ name: "threshold", label: "涨停阈值(%)", type: "float", gt: 0, le: 100, required: false }],
    },
  ],
};

describe("validateCondition", () => {
  it("通过合法叶子，并尊重 f.required === false（如无 threshold 的 LIMIT_UP）", () => {
    expect(validateCondition({ type: "PCT_CHANGE", threshold: 5, direction: "up" }, meta)).toEqual([]);
    expect(validateCondition({ type: "LIMIT_UP" }, meta)).toEqual([]);
  });

  it("报告数值缺失、越界、非整数天数与非法枚举", () => {
    expect(validateCondition({ type: "PCT_CHANGE" }, meta)).toEqual(["涨跌幅/阈值: 数值必填"]);
    expect(validateCondition({ type: "PCT_CHANGE", threshold: 101 }, meta)).toEqual(["涨跌幅/阈值: 绝对值需 ≤ 100"]);
    expect(validateCondition({ type: "PCT_CHANGE", threshold: 1, direction: "x" }, meta)).toEqual([
      "涨跌幅/方向: 取值非法",
    ]);
    expect(validateCondition({ type: "CONSEC_UP", days: 3 }, meta)).toEqual([]);
    expect(validateCondition({ type: "CONSEC_UP", days: 2.5 }, meta).length).toBeGreaterThan(0);
  });

  it("按 meta.groups 限制组合深度与条数", () => {
    const leaf = { type: "VOLUME_ABOVE", threshold: 1 };
    expect(validateCondition({ all: [leaf, leaf, leaf, leaf] }, meta)).toContain("单组最多 3 个条件");
    expect(validateCondition({ all: [{ any: [{ all: [leaf] }] }] }, meta)).toContain("组合嵌套超过 2 层");
    expect(validateCondition({ any: [] }, meta)).toContain("组合条件不能为空");
  });
});

describe("conditionToRuleInput", () => {
  it("VOLUME_ABOVE / VOLUME_BELOW / AMOUNT_ABOVE / PCT_RANGE 映射为 INDICATOR", () => {
    expect(conditionToRuleInput({ type: "VOLUME_ABOVE", threshold: 1000 }, "A_SHARE", "600000")).toEqual({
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
    expect(conditionToRuleInput({ type: "VOLUME_BELOW", threshold: 500 }, "A_SHARE", "600000")).toEqual({
      ok: true,
      rule: {
        market: "A_SHARE",
        symbol: "600000",
        ruleType: "INDICATOR",
        condition: JSON.stringify({ indicator: "VOLUME", op: "<", value: 500 }),
        cooldownSec: 60,
        status: 1,
      },
    });
    expect(conditionToRuleInput({ type: "AMOUNT_ABOVE", threshold: 1e8 }, "A_SHARE", "600000")).toEqual({
      ok: true,
      rule: {
        market: "A_SHARE",
        symbol: "600000",
        ruleType: "INDICATOR",
        condition: JSON.stringify({ indicator: "AMOUNT", op: ">", value: 1e8 }),
        cooldownSec: 60,
        status: 1,
      },
    });
    expect(conditionToRuleInput({ type: "PCT_RANGE", low_pct: 2, high_pct: 5 }, "A_SHARE", "600000")).toEqual({
      ok: true,
      rule: {
        market: "A_SHARE",
        symbol: "600000",
        ruleType: "INDICATOR",
        condition: JSON.stringify({ low_pct: 2, high_pct: 5, indicator: "PCT_RANGE" }),
        cooldownSec: 60,
        status: 1,
      },
    });
  });

  it("非空组合条件映射为 INDICATOR/COMPOSITE，并归一化 AMPLITUDE_ABOVE 与 LIMIT_UP 叶子", () => {
    const r = conditionToRuleInput(
      {
        all: [
          { type: "PCT_CHANGE", threshold: 3, direction: "up" },
          { type: "AMOUNT_ABOVE", threshold: 1e8 },
          { type: "AMPLITUDE_ABOVE", threshold: 5 },
          { type: "LIMIT_UP" },
        ],
      },
      "A_SHARE",
      "600000",
    );
    expect(r.ok).toBe(true);
    if (r.ok) {
      expect(r.rule.ruleType).toBe("INDICATOR");
      expect(JSON.parse(r.rule.condition)).toEqual({
        indicator: "COMPOSITE",
        all: [
          { type: "PCT_CHANGE", threshold: 3, direction: "up" },
          { type: "AMOUNT_ABOVE", threshold: 1e8 },
          { type: "AMPLITUDE_ABOVE", value: 5 },
          { type: "LIMIT_UP", threshold: 9.8 },
        ],
      });
    }
    expect(conditionToRuleInput({ all: [{ type: "LIMIT_UP", threshold: 0 }] }, "A_SHARE", "600000").ok).toBe(false);
    expect(conditionToRuleInput({ all: [] }, "A_SHARE", "600000").ok).toBe(false);
    expect(conditionToRuleInput({ type: "UNKNOWN", mode: "explain" }, "A_SHARE", "600000").ok).toBe(false);
    expect(conditionToRuleInput({ type: "MA_BULL" }, "A_SHARE", "600000").ok).toBe(false);
  });
});

describe("describeCondition & describeRule", () => {
  it("组合条件与 INDICATOR/AMPLITUDE、INDICATOR/LIMIT_UP 中文化，绝不渲染 LIMIT_UP > 0", () => {
    expect(
      describeCondition({
        all: [
          { type: "PCT_CHANGE", threshold: 3, direction: "up" },
          { type: "PRICE_BELOW", threshold: 9 },
        ],
      }),
    ).toBe("涨幅 ≥ 3% 且 价格 < 9 元");
    expect(describeCondition("{bad")).toBe("{bad");
    expect(describeCondition({ type: "INDICATOR", indicator: "AMPLITUDE", op: ">", value: 5.5 })).toBe("振幅 ≥ 5.5%");
    expect(describeCondition({ type: "INDICATOR", indicator: "LIMIT_UP" })).toBe("涨停");
    expect(describeCondition({ type: "INDICATOR", indicator: "LIMIT_UP", threshold: 19.8 })).toBe("涨停（阈值 19.8%）");
    expect(describeCondition({ type: "INDICATOR", indicator: "LIMIT_UP", threshold: 4.8, st: true })).toBe(
      "ST 涨停（阈值 4.8%）",
    );
    expect(describeRule({ ruleType: "INDICATOR", condition: '{"indicator":"LIMIT_UP"}' })).toBe("涨停");
    expect(describeRule({ ruleType: "INDICATOR", condition: '{"indicator":"AMPLITUDE","op":">","value":6}' })).toBe(
      "振幅 ≥ 6%",
    );
    expect(RULE_TYPE_LABELS.INDICATOR).toBe("指标");
    expect(RULE_TYPE_LABELS.COMPOSITE).toBe("组合条件");
    expect(ruleTypeLabel("COMPOSITE")).toBe("组合条件");
  });
});

describe("snapshotRowsToQuotes", () => {
  const row = (symbol: string | undefined, last: number) => ({ symbol, last, pct: 0, vol: 0, ts: 1 });

  it("仅保留带有效 symbol 的行，兼容裸代码与市场前缀，丢弃无 symbol 行不做位置猜测", () => {
    const quotes = snapshotRowsToQuotes(
      "A_SHARE",
      ["600000", "600001"],
      [row(" A_SHARE:600001 ", 3), { symbol: "600000", last: 1, pct: 2, vol: 3, ts: 4 }, row(undefined, 9), row("", 8)],
    );
    expect(quotes).toEqual([
      { symbol: "A_SHARE:600001", last: 3, pct: 0, vol: 0, ts: 1 },
      { symbol: "A_SHARE:600000", last: 1, pct: 2, vol: 3, ts: 4 },
    ]);
    expect(snapshotRowsToQuotes("A_SHARE", ["600000"], [row(undefined, 2)])).toEqual([]);
  });
});

describe("format / market / screen-filters / screener-constants", () => {
  it("fmtPrice / fmtPct / fmtVol 对 null/undefined/NaN 返回占位符", () => {
    expect(fmtPrice(null)).toBe("—");
    expect(fmtPrice(undefined)).toBe("—");
    expect(fmtPrice(Number.NaN)).toBe("—");
    expect(fmtPrice(123.456)).toBe("123.46");
    expect(fmtPrice(12.3456)).toBe("12.3456");
    expect(fmtPct(null)).toBe("—");
    expect(fmtPct(3.2)).toBe("+3.20%");
    expect(fmtVol(undefined)).toBe("—");
    expect(fmtVol(1.5e8)).toBe("1.50亿");
  });

  it("normalizeSymbolKey / stripMarketPrefix / formatSymbolLabel 规整标的", () => {
    expect(stripMarketPrefix(" A_SHARE:600519 ")).toBe("600519");
    expect(stripMarketPrefix("600519")).toBe("600519");
    expect(normalizeSymbolKey("600519")).toBe("A_SHARE:600519");
    expect(normalizeSymbolKey("HK: 00700")).toBe("HK:00700");
    expect(normalizeSymbolKey("  ")).toBe("");
    expect(formatSymbolLabel("A_SHARE:600519", "贵州茅台")).toBe("600519 贵州茅台");
    expect(formatSymbolLabel("600519")).toBe("600519");
  });

  it("BOARD_LABELS / describeScreenFilters / parseScreenFilters 与 screener-constants", () => {
    expect(BOARD_LABELS.STAR).toBe("科创板");
    const tags = describeScreenFilters({ exclude_st: true, boards: ["MAIN", "STAR"], pe_max: 20 });
    expect(tags.map((t) => t.label)).toEqual(["排除 ST/*ST", "板块：主板/科创板", "PE ≤ 20"]);
    expect(parseScreenFilters('{"exclude_st":true}')).toEqual({ exclude_st: true });
    expect(parseScreenFilters("{bad")).toBeNull();
    expect(QUICK_PROMPTS.length).toBeGreaterThan(0);
    expect(CHANNEL_OPTIONS.some((c) => c.value === "wecom")).toBe(true);
    expect(INTERVAL_OPTIONS.some((i) => i.value === 60)).toBe(true);
    expect(FALLBACK_SORTS.length).toBeGreaterThan(0);
  });
});

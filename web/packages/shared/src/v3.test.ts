import { describe, expect, it } from "vitest";
import { conditionToRuleInput, describeCondition, hasDailyIndicator, validateCondition } from "./condition";
import type { AIMeta, AITypeMeta } from "./contract";
import {
  escapeCsvCell,
  HOOK_TEMPLATE_SAMPLE,
  HOOK_TEMPLATE_VARIABLES,
  renderHookTemplatePreview,
  rowsToCsv,
} from "./csv";
import { SCREENER_TEMPLATES } from "./templates";

function metaWith(types: AITypeMeta[]): AIMeta {
  return {
    condition_version: 2,
    groups: { max_depth: 2, max_items: 10 },
    query_types: types,
  };
}

const newTypeMeta = metaWith([
  { type: "ABOVE_MA", label: "站上均线", rule_type: "", scope: "daily", fields: [] },
  { type: "VOL_RATIO_ABOVE", label: "量比", rule_type: "", scope: "daily", fields: [] },
  { type: "AMPLITUDE_ABOVE", label: "振幅", rule_type: "INDICATOR", scope: "realtime", fields: [] },
  { type: "CONSEC_DOWN", label: "连跌", rule_type: "", scope: "daily", fields: [] },
  { type: "MACD_DEATH", label: "MACD 死叉", rule_type: "", scope: "daily", fields: [] },
  { type: "LIMIT_UP", label: "涨停", rule_type: "INDICATOR", scope: "realtime", fields: [] },
]);

describe("6 类新增条件：中文描述与校验", () => {
  it("describeCondition 输出中文描述", () => {
    expect(describeCondition({ type: "ABOVE_MA", period: 20 })).toBe("站上 20 日均线");
    expect(describeCondition({ type: "VOL_RATIO_ABOVE", threshold: 2 })).toBe("量比 ≥ 2 倍");
    expect(describeCondition({ type: "AMPLITUDE_ABOVE", threshold: 5.5 })).toBe("振幅 ≥ 5.5%");
    expect(describeCondition({ type: "AMPLITUDE_ABOVE", value: 6 })).toBe("振幅 ≥ 6%");
    expect(describeCondition({ type: "CONSEC_DOWN", days: 3 })).toBe("连跌 ≥ 3 天");
    expect(describeCondition({ type: "MACD_DEATH" })).toBe("MACD 死叉");
    expect(describeCondition({ type: "LIMIT_UP" })).toBe("涨停");
    expect(describeCondition({ type: "LIMIT_UP", threshold: 19.8 })).toContain("涨停");
    for (const node of [
      { type: "ABOVE_MA", period: 10 },
      { type: "VOL_RATIO_ABOVE", threshold: 1.5 },
      { type: "AMPLITUDE_ABOVE", threshold: 4 },
      { type: "CONSEC_DOWN", days: 5 },
      { type: "MACD_DEATH" },
      { type: "LIMIT_UP" },
    ]) {
      expect(describeCondition(node)).toMatch(/[\u4e00-\u9fff]/);
    }
  });

  it("合法条件通过校验，非法参数返回中文错误", () => {
    expect(validateCondition({ type: "ABOVE_MA", period: 20 }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "ABOVE_MA" }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "ABOVE_MA", period: 7 }, newTypeMeta).join()).toContain("5/10/20/60");
    expect(validateCondition({ type: "VOL_RATIO_ABOVE", threshold: 2 }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "VOL_RATIO_ABOVE", threshold: 0 }, newTypeMeta).length).toBeGreaterThan(0);
    expect(validateCondition({ type: "VOL_RATIO_ABOVE", threshold: 101 }, newTypeMeta).length).toBeGreaterThan(0);
    expect(validateCondition({ type: "AMPLITUDE_ABOVE", threshold: 10 }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "AMPLITUDE_ABOVE", value: 10 }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "AMPLITUDE_ABOVE", threshold: -1 }, newTypeMeta).length).toBeGreaterThan(0);
    expect(validateCondition({ type: "CONSEC_DOWN", days: 3 }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "CONSEC_DOWN", days: 2.5 }, newTypeMeta).length).toBeGreaterThan(0);
    expect(validateCondition({ type: "CONSEC_DOWN", days: 21 }, newTypeMeta).length).toBeGreaterThan(0);
    expect(validateCondition({ type: "MACD_DEATH" }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "LIMIT_UP" }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "LIMIT_UP", threshold: 9.8 }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "LIMIT_UP", value: 19.8 }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "LIMIT_UP", threshold: 4.8, st: true }, newTypeMeta)).toEqual([]);
    expect(validateCondition({ type: "LIMIT_UP", threshold: 120 }, newTypeMeta).length).toBeGreaterThan(0);
    expect(validateCondition({ type: "LIMIT_UP", value: 0 }, newTypeMeta).length).toBeGreaterThan(0);
    expect(validateCondition({ type: "LIMIT_UP", threshold: 9.8, value: 19.8 }, newTypeMeta).length).toBeGreaterThan(0);
    expect(validateCondition({ type: "LIMIT_UP", st: "yes" }, newTypeMeta).length).toBeGreaterThan(0);
  });

  it("日频专属条件不可直接创建实时订阅，实时新条件映射为 INDICATOR", () => {
    expect(hasDailyIndicator({ type: "ABOVE_MA", period: 20 })).toBe(true);
    expect(hasDailyIndicator({ type: "VOL_RATIO_ABOVE", threshold: 2 })).toBe(true);
    expect(hasDailyIndicator({ type: "CONSEC_DOWN", days: 3 })).toBe(true);
    expect(hasDailyIndicator({ type: "MACD_DEATH" })).toBe(true);
    expect(hasDailyIndicator({ type: "AMPLITUDE_ABOVE", threshold: 5 })).toBe(false);
    expect(hasDailyIndicator({ type: "LIMIT_UP" })).toBe(false);
    expect(conditionToRuleInput({ type: "MACD_DEATH" }, "A_SHARE", "600000").ok).toBe(false);

    const amp = conditionToRuleInput({ type: "AMPLITUDE_ABOVE", threshold: 5 }, "A_SHARE", "600000");
    expect(amp).toEqual({
      ok: true,
      rule: {
        market: "A_SHARE",
        symbol: "600000",
        ruleType: "INDICATOR",
        condition: JSON.stringify({ indicator: "AMPLITUDE", op: ">", value: 5 }),
        cooldownSec: 60,
        status: 1,
      },
    });
    const limitUp = conditionToRuleInput({ type: "LIMIT_UP" }, "A_SHARE", "600000");
    expect(limitUp.ok).toBe(true);
    if (limitUp.ok) {
      const cond = JSON.parse(limitUp.rule.condition);
      expect(cond).toEqual({ indicator: "LIMIT_UP", threshold: 9.8 });
      expect(cond).not.toHaveProperty("value");
    }
    const limitUpSt = conditionToRuleInput({ type: "LIMIT_UP", threshold: 4.8, st: true }, "A_SHARE", "000001");
    expect(limitUpSt.ok).toBe(true);
    if (limitUpSt.ok) {
      expect(JSON.parse(limitUpSt.rule.condition)).toEqual({ indicator: "LIMIT_UP", threshold: 4.8, st: true });
    }
    const limitUpAlias = conditionToRuleInput({ type: "LIMIT_UP", value: 19.8 }, "A_SHARE", "300750");
    expect(limitUpAlias.ok).toBe(true);
    if (limitUpAlias.ok) {
      expect(JSON.parse(limitUpAlias.rule.condition)).toEqual({ indicator: "LIMIT_UP", threshold: 19.8 });
    }
    expect(conditionToRuleInput({ type: "LIMIT_UP", value: 0 }, "A_SHARE", "600000").ok).toBe(false);
    expect(conditionToRuleInput({ type: "LIMIT_UP", threshold: 9.8, value: 19.8 }, "A_SHARE", "600000").ok).toBe(false);
    expect(conditionToRuleInput({ type: "LIMIT_UP", st: "yes" }, "A_SHARE", "600000").ok).toBe(false);
    expect(conditionToRuleInput({ type: "AMPLITUDE_ABOVE", threshold: 0 }, "A_SHARE", "600000").ok).toBe(false);
  });
});

describe("SCREENER_TEMPLATES", () => {
  it("提供 8 套分类精选模板并包含全部必选名称", () => {
    expect(SCREENER_TEMPLATES).toHaveLength(8);
    expect(SCREENER_TEMPLATES.map((t) => t.name)).toEqual([
      "趋势多头放量",
      "超跌 RSI 企稳",
      "低估值高 ROE 蓝筹",
      "主力资金异动",
      "连涨创 20 日新高",
      "均线多头+MACD 金叉",
      "放量突破 20 日均线",
      "涨停强势股",
    ]);
    expect(new Set(SCREENER_TEMPLATES.map((t) => t.id)).size).toBe(8);
    for (const t of SCREENER_TEMPLATES) {
      expect(t.description.length).toBeGreaterThan(0);
      expect(t.category.length).toBeGreaterThan(0);
      expect(t.sortBy.length).toBeGreaterThan(0);
      expect(Object.keys(t.condition).length).toBeGreaterThan(0);
    }
    expect(SCREENER_TEMPLATES.some((t) => JSON.stringify(t.condition).includes("ABOVE_MA"))).toBe(true);
    expect(SCREENER_TEMPLATES.some((t) => JSON.stringify(t.condition).includes("LIMIT_UP"))).toBe(true);
  });
});

describe("rowsToCsv", () => {
  it("带 BOM、规范列标签与自定义取值函数，正确转义逗号/引号/换行", () => {
    const csv = rowsToCsv(
      [
        { symbol: "600519", name: "贵州茅台", note: 'a,b"c\nd' },
        { symbol: "000001", name: "平安银行", note: null },
      ],
      [
        { key: "symbol", label: "代码" },
        { key: "name", label: "名称" },
        { key: "note", label: "备注" },
      ],
    );
    expect(csv.startsWith("\uFEFF")).toBe(true);
    expect(csv).toContain("代码,名称,备注");
    expect(csv).toContain('600519,贵州茅台,"a,b""c\nd"');
    expect(csv).toContain("000001,平安银行,");

    const computed = rowsToCsv([{ a: 1, b: 2 }], [{ key: "x", label: "和", value: (r) => r.a + r.b }]);
    expect(computed).toContain("和\n3");
  });

  it("防 CSV 公式注入：字符串以 = + - @ 开头前置单引号，数值负数保持原样", () => {
    expect(escapeCsvCell("=SUM(A1)")).toBe("'=SUM(A1)");
    expect(escapeCsvCell("+1")).toBe("'+1");
    expect(escapeCsvCell("-2+3")).toBe("'-2+3");
    expect(escapeCsvCell("@cmd")).toBe("'@cmd");
    expect(escapeCsvCell(-2)).toBe("-2");
    const csv = rowsToCsv(
      [{ a: "=1+1", b: "@x", c: "+y", d: "-z" }],
      [
        { key: "a", label: "a" },
        { key: "b", label: "b" },
        { key: "c", label: "c" },
        { key: "d", label: "d" },
      ],
    );
    expect(csv.split("\n")[1]).toBe("'=1+1,'@x,'+y,'-z");
  });
});

describe("renderHookTemplatePreview", () => {
  it("内置模拟样本覆盖全部 12 个统一模板变量", () => {
    expect(HOOK_TEMPLATE_VARIABLES).toHaveLength(12);
    for (const v of HOOK_TEMPLATE_VARIABLES) {
      expect(HOOK_TEMPLATE_SAMPLE[v]).toBeDefined();
      expect(renderHookTemplatePreview(`{{${v}}}`)).not.toBe("");
    }
  });

  it("替换常见占位符并支持空白、点路径、对象 JSON 与缺失字段", () => {
    const sample = { symbol: "600519", name: "贵州茅台", price: 1688, pct: 3.25, title: "涨幅 ≥ 3%" };
    expect(renderHookTemplatePreview("{{symbol}} {{ name }} 价格={{price}} 涨幅={{pct}}%（{{missing}}）", sample)).toBe(
      "600519 贵州茅台 价格=1688 涨幅=3.25%（）",
    );
    expect(renderHookTemplatePreview("{{a.b}}", { a: { b: "ok" } })).toBe("ok");
    expect(renderHookTemplatePreview("{{obj}}", { obj: { x: 1 } })).toBe('{"x":1}');
  });
});

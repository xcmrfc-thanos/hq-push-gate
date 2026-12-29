// 跨语言条件契约夹具测试：消费 proto/fixtures/conditions/{valid,invalid}_{query,rule}.json。
import { describe, expect, it } from "vitest";
import invalidQueryFixture from "../../../../proto/fixtures/conditions/invalid_query.json";
import invalidRuleFixture from "../../../../proto/fixtures/conditions/invalid_rule.json";
import validQueryFixture from "../../../../proto/fixtures/conditions/valid_query.json";
import validRuleFixture from "../../../../proto/fixtures/conditions/valid_rule.json";
import { type CondNode, isUnknownCondition, validateCondition, validateRuleCondition } from "./condition";
import type { AIMeta } from "./contract";

interface QueryFixtureCase {
  name: string;
  input: CondNode;
  canonical?: CondNode;
}

interface RuleFixtureCase {
  name: string;
  ruleType: string;
  input: CondNode;
  canonical?: CondNode;
}

/** 与 services/ai-query/app/api/routes.py build_meta(include_extended=True) 保持一致的完整白名单元数据。 */
const FULL_META: AIMeta = {
  condition_version: 2,
  groups: { max_depth: 2, max_items: 10, subscribable: true },
  query_types: [
    {
      type: "PRICE_ABOVE",
      label: "价格高于",
      rule_type: "PRICE_ABOVE",
      scope: "realtime",
      fields: [{ name: "threshold", label: "价格(元)", type: "float", gt: 0, le: 1_000_000 }],
    },
    {
      type: "PRICE_BELOW",
      label: "价格低于",
      rule_type: "PRICE_BELOW",
      scope: "realtime",
      fields: [{ name: "threshold", label: "价格(元)", type: "float", gt: 0, le: 1_000_000 }],
    },
    {
      type: "PRICE_RANGE",
      label: "价格区间",
      rule_type: "PRICE_RANGE",
      scope: "realtime",
      fields: [
        { name: "low", label: "最低价(元)", type: "float", gt: 0, le: 1_000_000 },
        { name: "high", label: "最高价(元)", type: "float", gt: 0, le: 1_000_000 },
      ],
    },
    {
      type: "PCT_CHANGE",
      label: "涨跌幅(%)",
      rule_type: "PCT_CHANGE",
      scope: "realtime",
      fields: [
        { name: "threshold", label: "涨跌幅(%)", type: "float", ne: 0, ale: 100 },
        { name: "direction", label: "方向", type: "enum", values: ["up", "down", "both"], required: false },
        { name: "limit", label: "涨跌停预警", type: "bool", required: false },
      ],
    },
    {
      type: "VOLUME_ABOVE",
      label: "成交量高于(股)",
      rule_type: "INDICATOR",
      scope: "realtime",
      fields: [{ name: "threshold", label: "成交量(股)", type: "float", gt: 0, le: 1e12 }],
    },
    {
      type: "VOLUME_BELOW",
      label: "成交量低于(股)",
      rule_type: "INDICATOR",
      scope: "realtime",
      fields: [{ name: "threshold", label: "成交量(股)", type: "float", gt: 0, le: 1e12 }],
    },
    {
      type: "PCT_RANGE",
      label: "涨跌幅区间(%)",
      rule_type: "INDICATOR",
      scope: "realtime",
      fields: [
        { name: "low_pct", label: "最低涨跌幅(%)", type: "float", ge: -100, le: 100 },
        { name: "high_pct", label: "最高涨跌幅(%)", type: "float", ge: -100, le: 100 },
        { name: "direction", label: "方向", type: "enum", values: ["up", "down", "both"], required: false },
      ],
    },
    {
      type: "AMOUNT_ABOVE",
      label: "成交额高于(元)",
      rule_type: "INDICATOR",
      scope: "realtime",
      fields: [{ name: "threshold", label: "成交额(元)", type: "float", gt: 0, le: 1e15 }],
    },
    { type: "MA_BULL", label: "均线多头排列", rule_type: "", scope: "daily", fields: [] },
    { type: "MACD_GOLDEN", label: "MACD 金叉", rule_type: "", scope: "daily", fields: [] },
    {
      type: "RSI_BELOW",
      label: "RSI 超卖",
      rule_type: "",
      scope: "daily",
      fields: [{ name: "threshold", label: "RSI14 上限", type: "float", gt: 0, le: 99 }],
    },
    {
      type: "RSI_ABOVE",
      label: "RSI 强势",
      rule_type: "",
      scope: "daily",
      fields: [{ name: "threshold", label: "RSI14 下限", type: "float", gt: 0, le: 99 }],
    },
    {
      type: "NEW_HIGH",
      label: "创阶段新高",
      rule_type: "",
      scope: "daily",
      fields: [{ name: "period", label: "周期(日)", type: "enum", values: ["20", "60"] }],
    },
    {
      type: "CONSEC_UP",
      label: "连续上涨天数",
      rule_type: "",
      scope: "daily",
      fields: [{ name: "days", label: "连涨天数", type: "float", ge: 2, le: 20 }],
    },
    {
      type: "ABOVE_MA",
      label: "站上 N 日均线",
      rule_type: "",
      scope: "daily",
      fields: [{ name: "period", label: "均线周期(日)", type: "enum", values: ["5", "10", "20", "60"] }],
    },
    {
      type: "VOL_RATIO_ABOVE",
      label: "5日放量(倍)",
      rule_type: "",
      scope: "daily",
      fields: [{ name: "threshold", label: "量比下限", type: "float", gt: 0, le: 100 }],
    },
    {
      type: "AMPLITUDE_ABOVE",
      label: "振幅高于(%)",
      rule_type: "INDICATOR",
      scope: "realtime",
      fields: [{ name: "threshold", label: "振幅下限(%)", type: "float", gt: 0, le: 100 }],
    },
    {
      type: "CONSEC_DOWN",
      label: "连续下跌天数",
      rule_type: "",
      scope: "daily",
      fields: [{ name: "days", label: "连跌天数", type: "float", ge: 2, le: 20 }],
    },
    { type: "MACD_DEATH", label: "MACD 死叉", rule_type: "", scope: "daily", fields: [] },
    {
      type: "LIMIT_UP",
      label: "涨停",
      rule_type: "INDICATOR",
      scope: "realtime",
      fields: [
        { name: "threshold", label: "涨停阈值(%)", type: "float", gt: 0, le: 100, default: 9.8, required: false },
      ],
    },
  ],
};

describe("proto/fixtures/conditions 跨语言一致性校验", () => {
  const validQueries = validQueryFixture.cases as QueryFixtureCase[];
  const invalidQueries = invalidQueryFixture.cases as QueryFixtureCase[];
  const validRules = validRuleFixture.cases as RuleFixtureCase[];
  const invalidRules = invalidRuleFixture.cases as RuleFixtureCase[];

  it("valid_query.json 全部合法用例通过校验（UNKNOWN 归类为 isUnknownCondition）", () => {
    expect(validQueries.length).toBeGreaterThan(0);
    for (const c of validQueries) {
      if (isUnknownCondition(c.input)) {
        expect(c.input.type).toBe("UNKNOWN");
        continue;
      }
      expect(validateCondition(c.input, FULL_META), `valid_query case=${c.name}`).toEqual([]);
    }
  });

  it("invalid_query.json 全部非法用例被 validateCondition 拒绝", () => {
    expect(invalidQueries.length).toBeGreaterThan(0);
    for (const c of invalidQueries) {
      expect(validateCondition(c.input, FULL_META).length, `invalid_query case=${c.name}`).toBeGreaterThan(0);
    }
  });

  it("valid_rule.json 全部合法规则通过 validateRuleCondition", () => {
    expect(validRules.length).toBeGreaterThan(0);
    for (const c of validRules) {
      expect(validateRuleCondition(c.ruleType, c.input), `valid_rule case=${c.name}`).toEqual([]);
    }
  });

  it("invalid_rule.json 全部非法规则被 validateRuleCondition 拒绝", () => {
    expect(invalidRules.length).toBeGreaterThan(0);
    for (const c of invalidRules) {
      expect(validateRuleCondition(c.ruleType, c.input).length, `invalid_rule case=${c.name}`).toBeGreaterThan(0);
    }
  });
});

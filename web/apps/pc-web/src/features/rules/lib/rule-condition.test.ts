import type { AlertRule } from "@hq/shared";
import { describe, expect, it } from "vitest";
import {
  buildDryRunInput,
  buildRulePayload,
  describeRuleCondition,
  formatRuleTypeLabel,
  parseRuleEndpointIds,
  parseRuleToForm,
  RULE_CONDITION_OPTIONS,
  type RuleFormValues,
  toRuleInput,
  toSymbolOptions,
} from "./rule-condition";

const base: RuleFormValues = { market: "A_SHARE", symbol: "600519", kind: "PRICE_ABOVE", threshold: 1500 };

describe("toRuleInput", () => {
  it("价格与区间类型", () => {
    expect(toRuleInput(base)).toEqual({ ruleType: "PRICE_ABOVE", condition: { threshold: 1500 } });
    expect(toRuleInput({ ...base, kind: "PRICE_BELOW", threshold: 10 })).toEqual({
      ruleType: "PRICE_BELOW",
      condition: { threshold: 10 },
    });
    expect(toRuleInput({ ...base, kind: "PRICE_RANGE", low: 9, high: 11 })).toEqual({
      ruleType: "PRICE_RANGE",
      condition: { low: 9, high: 11 },
    });
  });

  it("PCT_CHANGE 携带 direction", () => {
    expect(toRuleInput({ ...base, kind: "PCT_CHANGE", threshold: 5, direction: "down" })).toEqual({
      ruleType: "PCT_CHANGE",
      condition: { threshold: 5, direction: "down" },
    });
  });

  it("INDICATOR 全类型：VOLUME </>、AMOUNT >、PCT_RANGE", () => {
    expect(toRuleInput({ ...base, kind: "VOLUME_ABOVE", value: 1000 })).toEqual({
      ruleType: "INDICATOR",
      condition: { indicator: "VOLUME", op: ">", value: 1000 },
    });
    expect(toRuleInput({ ...base, kind: "VOLUME_BELOW", value: 500 })).toEqual({
      ruleType: "INDICATOR",
      condition: { indicator: "VOLUME", op: "<", value: 500 },
    });
    expect(toRuleInput({ ...base, kind: "AMOUNT_ABOVE", value: 100000000 })).toEqual({
      ruleType: "INDICATOR",
      condition: { indicator: "AMOUNT", op: ">", value: 100000000 },
    });
    expect(toRuleInput({ ...base, kind: "PCT_RANGE", lowPct: -3, highPct: 5, direction: "both" })).toEqual({
      ruleType: "INDICATOR",
      condition: { indicator: "PCT_RANGE", low_pct: -3, high_pct: 5, direction: "both" },
    });
  });

  it("COMPOSITE 生成对齐 hq-rule-core 的 all/any 组合叶子（含 AMPLITUDE 与 LIMIT_UP）", () => {
    expect(
      toRuleInput({
        ...base,
        kind: "COMPOSITE",
        compositeMode: "any",
        compositeItems: [
          { kind: "PRICE_ABOVE", threshold: 10 },
          { kind: "VOLUME_BELOW", value: 5000 },
          { kind: "PCT_RANGE", lowPct: -2, highPct: 4 },
          { kind: "AMPLITUDE_ABOVE", threshold: 6 },
          { kind: "LIMIT_UP", threshold: 9.8, st: true },
        ],
      }),
    ).toEqual({
      ruleType: "INDICATOR",
      condition: {
        indicator: "COMPOSITE",
        any: [
          { type: "PRICE_ABOVE", threshold: 10 },
          { type: "VOLUME_BELOW", threshold: 5000 },
          { type: "PCT_RANGE", low_pct: -2, high_pct: 4 },
          { type: "AMPLITUDE", op: ">", value: 6 },
          { type: "LIMIT_UP", threshold: 9.8, st: true },
        ],
      },
    });
  });
});

describe("parseRuleToForm 回显与规范 endpointIds", () => {
  it("INDICATOR / COMPOSITE 全类型可编辑回显", () => {
    const rule: AlertRule = {
      id: "r1",
      market: "A_SHARE",
      symbol: "600519",
      ruleType: "INDICATOR",
      condition: JSON.stringify({
        indicator: "COMPOSITE",
        all: [
          { type: "PRICE_ABOVE", threshold: 10 },
          { type: "AMPLITUDE", op: ">", value: 6 },
          { type: "LIMIT_UP", threshold: 9.8, st: true },
        ],
      }),
      cooldownSec: 60,
      status: 1,
      endpointIds: ["ep1"],
    };
    const form = parseRuleToForm(rule);
    expect(form.kind).toBe("COMPOSITE");
    expect(form.compositeMode).toBe("all");
    expect(form.endpointIds).toEqual(["ep1"]);
    expect(form.compositeItems).toEqual([
      { kind: "PRICE_ABOVE", threshold: 10 },
      { kind: "AMPLITUDE_ABOVE", threshold: 6 },
      { kind: "LIMIT_UP", threshold: 9.8, st: true },
    ]);
    expect(
      parseRuleToForm({
        ...rule,
        ruleType: "INDICATOR",
        condition: '{"indicator":"PCT_RANGE","low_pct":-3,"high_pct":4,"direction":"up"}',
      }).kind,
    ).toBe("PCT_RANGE");
    expect(
      parseRuleToForm({ ...rule, ruleType: "INDICATOR", condition: '{"indicator":"VOLUME","op":"<","value":9}' }).kind,
    ).toBe("VOLUME_BELOW");
    expect(
      parseRuleToForm({ ...rule, ruleType: "PCT_CHANGE", condition: '{"threshold":5,"direction":"down"}' }).direction,
    ).toBe("down");
  });

  it("仅解析规范字段 endpointIds，不解析旧 endpointIdsJson", () => {
    const rule: AlertRule = {
      market: "A_SHARE",
      symbol: "600519",
      ruleType: "PRICE_ABOVE",
      condition: '{"threshold":10}',
      cooldownSec: 60,
      status: 1,
    };
    expect(parseRuleEndpointIds({ ...rule, endpointIds: ["ep3", " "] })).toEqual(["ep3"]);
    expect(parseRuleEndpointIds({ ...rule, endpointIdsJson: '["ep1"]' })).toEqual([]);
    expect(parseRuleEndpointIds(rule)).toEqual([]);
  });
});

describe("buildRulePayload", () => {
  it("仅提交规范字段 endpointIds，不再双写 endpointIdsJson", () => {
    const payload = buildRulePayload({ ...base, symbol: " 600519 ", endpointIds: ["ep1"] });
    expect(payload.symbol).toBe("600519");
    expect(payload.endpointIds).toEqual(["ep1"]);
    expect("endpointIdsJson" in payload).toBe(false);
    expect(JSON.parse(payload.condition)).toEqual({ threshold: 1500 });
  });

  it("编辑现有规则保留 id/status/version 并清空绑定", () => {
    const editing: AlertRule = {
      id: "r9",
      market: "HK",
      symbol: "00700",
      ruleType: "PRICE_ABOVE",
      condition: '{"threshold":300}',
      cooldownSec: 30,
      status: 0,
      version: 4,
    };
    const payload = buildRulePayload({ ...base, kind: "PRICE_ABOVE", threshold: 320, endpointIds: [] }, editing);
    expect(payload.id).toBe("r9");
    expect(payload.status).toBe(0);
    expect(payload.version).toBe(4);
    expect(payload.endpointIds).toEqual([]);
    expect("endpointIdsJson" in payload).toBe(false);
  });
});

describe("toSymbolOptions", () => {
  it("兼容裸代码与带市场前缀并去重", () => {
    expect(
      toSymbolOptions([
        { symbol: "600519", name: "贵州茅台" },
        { symbol: "A_SHARE:600519", name: "贵州茅台" },
        { symbol: "HK:00700", code: "00700", name: "腾讯控股" },
      ]),
    ).toEqual([
      { value: "600519", label: "600519 贵州茅台" },
      { value: "00700", label: "00700 腾讯控股" },
    ]);
  });
});

describe("AMPLITUDE_ABOVE / LIMIT_UP 与中文标签", () => {
  it("选项列表包含振幅与涨停，且 INDICATOR 生成规范形态", () => {
    const values = RULE_CONDITION_OPTIONS.map((o) => o.value);
    expect(values).toContain("AMPLITUDE_ABOVE");
    expect(values).toContain("LIMIT_UP");

    expect(toRuleInput({ ...base, kind: "AMPLITUDE_ABOVE", threshold: 5.5 })).toEqual({
      ruleType: "INDICATOR",
      condition: { indicator: "AMPLITUDE", op: ">", value: 5.5 },
    });
    expect(toRuleInput({ ...base, kind: "LIMIT_UP", threshold: undefined })).toEqual({
      ruleType: "INDICATOR",
      condition: { indicator: "LIMIT_UP", threshold: 9.8 },
    });
    expect(toRuleInput({ ...base, kind: "LIMIT_UP", threshold: 4.8, st: true })).toEqual({
      ruleType: "INDICATOR",
      condition: { indicator: "LIMIT_UP", threshold: 4.8, st: true },
    });
  });

  it("formatRuleTypeLabel 与 describeRuleCondition 输出规范中文标签", () => {
    const amp: AlertRule = {
      market: "A_SHARE",
      symbol: "600519",
      ruleType: "INDICATOR",
      condition: '{"indicator":"AMPLITUDE","op":">","value":5.5}',
      cooldownSec: 60,
      status: 1,
    };
    expect(formatRuleTypeLabel(amp)).toBe("振幅高于");
    expect(describeRuleCondition(amp)).toBe("振幅 ≥ 5.5%");

    const limitUp: AlertRule = {
      ...amp,
      condition: '{"indicator":"LIMIT_UP","threshold":9.8}',
    };
    expect(formatRuleTypeLabel(limitUp)).toBe("涨停");
    expect(describeRuleCondition(limitUp)).toContain("涨停");

    const composite: AlertRule = {
      ...amp,
      condition: JSON.stringify({
        indicator: "COMPOSITE",
        all: [
          { type: "AMPLITUDE", op: ">", value: 6 },
          { type: "LIMIT_UP", threshold: 9.8 },
        ],
      }),
    };
    expect(formatRuleTypeLabel(composite)).toBe("组合条件");
    expect(describeRuleCondition(composite)).toContain("振幅 ≥ 6%");
  });
});

describe("buildDryRunInput", () => {
  it("严格透传试跑契约字段", () => {
    const rule: AlertRule = {
      id: "r1",
      market: "A_SHARE",
      symbol: "600519",
      ruleType: "INDICATOR",
      condition: '{"indicator":"LIMIT_UP","threshold":9.8}',
      cooldownSec: 60,
      status: 1,
    };
    expect(buildDryRunInput(rule)).toEqual({
      market: "A_SHARE",
      symbol: "600519",
      ruleType: "INDICATOR",
      condition: '{"indicator":"LIMIT_UP","threshold":9.8}',
    });
  });
});

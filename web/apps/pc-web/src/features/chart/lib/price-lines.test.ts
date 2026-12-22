import type { AlertRule } from "@hq/shared";
import { describe, expect, it } from "vitest";
import {
  buildPriceAlertRule,
  extractPriceAlertLines,
  formatAlertPrice,
  normalizeRuleSymbol,
  PRICE_ALERT_OVERLAY_GROUP,
} from "./price-lines";

function rule(overrides: Partial<AlertRule>): AlertRule {
  return {
    id: "r1",
    market: "A_SHARE",
    symbol: "600000",
    ruleType: "PRICE_ABOVE",
    condition: JSON.stringify({ threshold: 12.5 }),
    cooldownSec: 60,
    status: 1,
    ...overrides,
  };
}

describe("chart price alert lines", () => {
  it("提取当前标的活跃价格预警（高于/低于/区间），忽略停用、其它标的与非价格类规则", () => {
    const rules: AlertRule[] = [
      rule({ id: "above", ruleType: "PRICE_ABOVE", condition: '{"threshold":12.5}' }),
      rule({ id: "below", ruleType: "PRICE_BELOW", condition: '{"threshold":"11.2"}' }),
      rule({ id: "range", ruleType: "PRICE_RANGE", condition: '{"low":10,"high":15.5}' }),
      rule({ id: "prefixed", symbol: "A_SHARE:600000", ruleType: "PRICE_ABOVE", condition: '{"threshold":13}' }),
      rule({ id: "disabled", status: 0, condition: '{"threshold":99}' }),
      rule({ id: "other-symbol", symbol: "600001", condition: '{"threshold":88}' }),
      rule({ id: "other-market", market: "HK", condition: '{"threshold":77}' }),
      rule({ id: "pct", ruleType: "PCT_CHANGE", condition: '{"threshold":5}' }),
      rule({ id: "bad", ruleType: "PRICE_ABOVE", condition: "not-json" }),
    ];

    const lines = extractPriceAlertLines(rules, "A_SHARE", "600000");
    expect(lines).toEqual([
      {
        id: "above:above",
        ruleId: "above",
        price: 12.5,
        direction: "above",
        ruleType: "PRICE_ABOVE",
        label: "高于 12.5",
      },
      {
        id: "below:below",
        ruleId: "below",
        price: 11.2,
        direction: "below",
        ruleType: "PRICE_BELOW",
        label: "低于 11.2",
      },
      {
        id: "range:range_low",
        ruleId: "range",
        price: 10,
        direction: "range_low",
        ruleType: "PRICE_RANGE",
        label: "区间下限 10",
      },
      {
        id: "range:range_high",
        ruleId: "range",
        price: 15.5,
        direction: "range_high",
        ruleType: "PRICE_RANGE",
        label: "区间上限 15.5",
      },
      {
        id: "prefixed:above",
        ruleId: "prefixed",
        price: 13,
        direction: "above",
        ruleType: "PRICE_ABOVE",
        label: "高于 13",
      },
    ]);
  });

  it("空列表或空标的返回空数组", () => {
    expect(extractPriceAlertLines(undefined, "A_SHARE", "600000")).toEqual([]);
    expect(extractPriceAlertLines([rule({})], "A_SHARE", " ")).toEqual([]);
  });

  it("symbol 归一化兼容裸代码与带市场前缀", () => {
    expect(normalizeRuleSymbol(" 600000 ", "A_SHARE")).toBe("600000");
    expect(normalizeRuleSymbol("A_SHARE:600000", "A_SHARE")).toBe("600000");
    expect(normalizeRuleSymbol("HK:00700", "A_SHARE")).toBe("HK:00700");
    expect(normalizeRuleSymbol("", "A_SHARE")).toBe("");
  });

  it("快捷建预警规则字段对齐 AlertRule 契约", () => {
    expect(buildPriceAlertRule({ market: "A_SHARE", symbol: " 600000 ", direction: "above", price: 12.5 })).toEqual({
      market: "A_SHARE",
      symbol: "600000",
      ruleType: "PRICE_ABOVE",
      condition: '{"threshold":12.5}',
      cooldownSec: 60,
      status: 1,
    });
    const below = buildPriceAlertRule({
      market: "A_SHARE",
      symbol: "600000",
      direction: "below",
      price: 9.8,
      cooldownSec: 30,
    });
    expect(below).toMatchObject({ ruleType: "PRICE_BELOW", cooldownSec: 30, status: 1 });
    expect(JSON.parse(below.condition)).toEqual({ threshold: 9.8 });
  });

  it("价格展示与 overlay 分组常量稳定", () => {
    expect(formatAlertPrice(12.5)).toBe("12.5");
    expect(formatAlertPrice(12)).toBe("12");
    expect(formatAlertPrice(0.123456789)).toBe("0.123457");
    expect(formatAlertPrice(Number.NaN)).toBe("-");
    expect(PRICE_ALERT_OVERLAY_GROUP).toBe("alert-price-lines");
  });
});

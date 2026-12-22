import { type AlertRule, describeCondition } from "@hq/shared";

const RULE_TYPE_LABELS: Record<string, string> = {
  PRICE_ABOVE: "价格高于",
  PRICE_BELOW: "价格低于",
  PRICE_RANGE: "价格区间",
  PCT_CHANGE: "涨跌幅",
  VOLUME_ABOVE: "成交量高于",
  VOLUME_BELOW: "成交量低于",
  AMOUNT_ABOVE: "成交额高于",
  INDICATOR: "指标",
};

export function ruleTypeLabel(ruleType: string): string {
  return RULE_TYPE_LABELS[ruleType] ?? ruleType;
}

/** 规则侧 type 在 ruleType 字段，条件 JSON 无 type（docs/04 RuleMsg 契约）。 */
export function describeRule(rule: Pick<AlertRule, "ruleType" | "condition">): string {
  try {
    const parsed = JSON.parse(rule.condition) as Record<string, unknown> | null;
    return describeCondition({ type: rule.ruleType, ...(parsed ?? {}) });
  } catch {
    return rule.condition;
  }
}

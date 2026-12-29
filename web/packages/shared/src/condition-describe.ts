// 条件与规则中文化描述（纯函数，展示层不抛错）。
import type { AlertRule } from "./contracts/alerts";
import { fmtVol } from "./format";

export type CondNode = Record<string, unknown>;
export type GroupKey = "all" | "any";

export function isGroupNode(n: unknown): boolean {
  return typeof n === "object" && n !== null && ("all" in n || "any" in n);
}

export function groupKey(n: CondNode): GroupKey {
  return "all" in n ? "all" : "any";
}

export function groupChildren(n: CondNode): CondNode[] {
  const children = n[groupKey(n)];
  return Array.isArray(children) ? (children as CondNode[]) : [];
}

/** 规则类型中文标签映射（覆盖实时规则、指标包装与组合条件）。 */
export const RULE_TYPE_LABELS: Readonly<Record<string, string>> = {
  PRICE_ABOVE: "价格高于",
  PRICE_BELOW: "价格低于",
  PRICE_RANGE: "价格区间",
  PCT_CHANGE: "涨跌幅",
  VOLUME_ABOVE: "成交量高于",
  VOLUME_BELOW: "成交量低于",
  AMOUNT_ABOVE: "成交额高于",
  PCT_RANGE: "涨跌幅区间",
  AMPLITUDE_ABOVE: "振幅高于",
  LIMIT_UP: "涨停",
  INDICATOR: "指标",
  COMPOSITE: "组合条件",
};

export function ruleTypeLabel(ruleType: string): string {
  return RULE_TYPE_LABELS[ruleType] ?? ruleType;
}

/** 条件中文化（输入为对象或 JSON 字符串）。未知形状回退原文，绝不抛错。 */
export function describeCondition(condition: CondNode | string): string {
  let node: CondNode;
  if (typeof condition === "string") {
    try {
      node = JSON.parse(condition) as CondNode;
    } catch {
      return condition;
    }
  } else {
    node = condition;
  }
  try {
    return describeNode(node);
  } catch {
    try {
      return JSON.stringify(node);
    } catch {
      return String(condition);
    }
  }
}

/** 规则条件中文化：规则侧 type 承载于 ruleType，condition JSON 不含顶层 type。 */
export function describeRule(rule: Pick<AlertRule, "ruleType" | "condition">): string {
  try {
    const parsed: unknown = JSON.parse(rule.condition);
    const obj = typeof parsed === "object" && parsed !== null && !Array.isArray(parsed) ? (parsed as CondNode) : {};
    return describeCondition({ type: rule.ruleType, ...obj });
  } catch {
    return rule.condition;
  }
}

function formatLimitUp(node: CondNode): string {
  const raw = node.threshold ?? node.value;
  const t = typeof raw === "number" && Number.isFinite(raw) ? raw : 0;
  const stPrefix = node.st === true ? "ST " : "";
  return t > 0 ? `${stPrefix}涨停（阈值 ${t}%）` : `${stPrefix}涨停`;
}

function describeNode(node: CondNode): string {
  if (isGroupNode(node) && !("type" in node)) {
    const joiner = groupKey(node) === "all" ? " 且 " : " 或 ";
    return groupChildren(node).map(describeNode).join(joiner);
  }
  const num = (k: string): number => Number(node[k] ?? 0);
  switch (node.type) {
    case "PRICE_ABOVE":
      return `价格 > ${num("threshold")} 元`;
    case "PRICE_BELOW":
      return `价格 < ${num("threshold")} 元`;
    case "PRICE_RANGE":
      return `${num("low")} ≤ 价格 ≤ ${num("high")} 元`;
    case "PCT_CHANGE": {
      const t = num("threshold");
      const limit = node.limit === true ? "接近涨跌停·" : "";
      if (node.direction === "up") return `${limit}涨幅 ≥ ${t}%`;
      if (node.direction === "down") return `${limit}跌幅 ≥ ${t}%`;
      return `${limit}涨跌幅 ≥ ${t}%`;
    }
    case "VOLUME_ABOVE":
      return `成交量 > ${fmtVol(num("threshold"))}`;
    case "VOLUME_BELOW":
      return `成交量 < ${fmtVol(num("threshold"))}`;
    case "AMOUNT_ABOVE":
      return `成交额 > ${fmtVol(num("threshold"))} 元`;
    case "PCT_RANGE":
      return `${num("low_pct")}% ≤ 涨跌幅 ≤ ${num("high_pct")}%`;
    case "MA_BULL":
      return "均线多头排列";
    case "MACD_GOLDEN":
      return "MACD 金叉";
    case "RSI_BELOW":
      return `RSI14 ≤ ${num("threshold")}`;
    case "RSI_ABOVE":
      return `RSI14 ≥ ${num("threshold")}`;
    case "NEW_HIGH":
      return `创 ${num("period") || 20} 日新高`;
    case "CONSEC_UP":
      return `连涨 ≥ ${num("days")} 天`;
    case "ABOVE_MA":
      return `站上 ${num("period") || 20} 日均线`;
    case "VOL_RATIO_ABOVE":
      return `量比 ≥ ${num("threshold")} 倍`;
    case "AMPLITUDE_ABOVE": {
      const val = typeof node.value === "number" ? node.value : num("threshold");
      return `振幅 ≥ ${val}%`;
    }
    case "CONSEC_DOWN":
      return `连跌 ≥ ${num("days")} 天`;
    case "MACD_DEATH":
      return "MACD 死叉";
    case "LIMIT_UP":
      return formatLimitUp(node);
    case "INDICATOR":
      return describeIndicator(node);
    default:
      if (node.indicator === "COMPOSITE" && isGroupNode(node)) {
        const joiner = groupKey(node) === "all" ? " 且 " : " 或 ";
        return groupChildren(node).map(describeNode).join(joiner);
      }
      return typeof node.type === "string" ? `${node.type}（未知条件）` : "未知条件";
  }
}

function describeIndicator(node: CondNode): string {
  const num = (k: string): number => Number(node[k] ?? 0);
  if (node.indicator === "VOLUME") {
    return `累计成交量 ${String(node.op ?? ">")} ${fmtVol(num("value"))}`;
  }
  if (node.indicator === "AMOUNT") {
    return `累计成交额 ${String(node.op ?? ">")} ${fmtVol(num("value"))} 元`;
  }
  if (node.indicator === "PCT_RANGE") {
    return `${num("low_pct")}% ≤ 涨跌幅 ≤ ${num("high_pct")}%`;
  }
  if (node.indicator === "AMPLITUDE") {
    const val = typeof node.value === "number" ? node.value : num("threshold");
    return `振幅 ≥ ${val}%`;
  }
  if (node.indicator === "LIMIT_UP") {
    return formatLimitUp(node);
  }
  if (node.indicator === "COMPOSITE" && isGroupNode(node)) {
    const joiner = groupKey(node) === "all" ? " 且 " : " 或 ";
    return groupChildren(node).map(describeNode).join(joiner);
  }
  return `${String(node.indicator ?? "指标")} ${String(node.op ?? ">")} ${num("value")}`;
}

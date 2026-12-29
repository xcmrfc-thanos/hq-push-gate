import {
  type AlertRule,
  type DryRunRuleInput,
  describeRule,
  type QuoteSearchItem,
  RULE_TYPE_LABELS,
  ruleTypeLabel,
  stripMarketPrefix,
} from "@hq/shared";

/** 规则表单支持的实时条件类型（与后端 hq-rule-core 契约对齐）。 */
export type RuleConditionKind =
  | "PRICE_ABOVE"
  | "PRICE_BELOW"
  | "PRICE_RANGE"
  | "PCT_CHANGE"
  | "VOLUME_ABOVE"
  | "VOLUME_BELOW"
  | "AMOUNT_ABOVE"
  | "PCT_RANGE"
  | "AMPLITUDE_ABOVE"
  | "LIMIT_UP"
  | "COMPOSITE";

export type CompositeLeafKind = Exclude<RuleConditionKind, "COMPOSITE">;
export type PctDirection = "up" | "down" | "both";

export const RULE_CONDITION_OPTIONS: { value: RuleConditionKind; label: string }[] = [
  { value: "PRICE_ABOVE", label: "价格高于" },
  { value: "PRICE_BELOW", label: "价格低于" },
  { value: "PRICE_RANGE", label: "价格区间" },
  { value: "PCT_CHANGE", label: "涨跌幅超过" },
  { value: "VOLUME_ABOVE", label: "成交量 >" },
  { value: "VOLUME_BELOW", label: "成交量 <" },
  { value: "AMOUNT_ABOVE", label: "成交额 >" },
  { value: "PCT_RANGE", label: "涨跌幅区间" },
  { value: "AMPLITUDE_ABOVE", label: "振幅 ≥" },
  { value: "LIMIT_UP", label: "涨停" },
  { value: "COMPOSITE", label: "组合条件（且/或）" },
];

export const COMPOSITE_LEAF_OPTIONS: { value: CompositeLeafKind; label: string }[] = RULE_CONDITION_OPTIONS.filter(
  (o): o is { value: CompositeLeafKind; label: string } => o.value !== "COMPOSITE",
);

export const PCT_DIRECTION_OPTIONS: { value: PctDirection; label: string }[] = [
  { value: "up", label: "上涨" },
  { value: "down", label: "下跌" },
  { value: "both", label: "双向" },
];

export interface CompositeLeafForm {
  kind: CompositeLeafKind;
  threshold?: number;
  low?: number;
  high?: number;
  value?: number;
  lowPct?: number;
  highPct?: number;
  direction?: PctDirection;
  st?: boolean;
}

export interface RuleFormValues {
  market: string;
  symbol: string;
  kind: RuleConditionKind;
  threshold?: number;
  low?: number;
  high?: number;
  value?: number;
  lowPct?: number;
  highPct?: number;
  direction?: PctDirection;
  st?: boolean;
  compositeMode?: "all" | "any";
  compositeItems?: CompositeLeafForm[];
  cooldownSec?: number;
  endpointIds?: string[];
}

interface ConditionPair {
  ruleType: string;
  condition: Record<string, unknown>;
}

/** 组合条件叶子序列化（对齐 hq-rule-core CompositeConditionParser 规范字段）。 */
function leafToCondition(leaf: CompositeLeafForm): Record<string, unknown> {
  switch (leaf.kind) {
    case "PRICE_ABOVE":
    case "PRICE_BELOW":
      return { type: leaf.kind, threshold: leaf.threshold };
    case "PRICE_RANGE":
      return { type: "PRICE_RANGE", low: leaf.low, high: leaf.high };
    case "PCT_CHANGE": {
      const out: Record<string, unknown> = { type: "PCT_CHANGE", threshold: leaf.threshold };
      if (leaf.direction) out.direction = leaf.direction;
      return out;
    }
    case "VOLUME_ABOVE":
    case "VOLUME_BELOW":
    case "AMOUNT_ABOVE":
      return { type: leaf.kind, threshold: leaf.value };
    case "PCT_RANGE": {
      const out: Record<string, unknown> = { type: "PCT_RANGE", low_pct: leaf.lowPct, high_pct: leaf.highPct };
      if (leaf.direction) out.direction = leaf.direction;
      return out;
    }
    case "AMPLITUDE_ABOVE":
      return { type: "AMPLITUDE", op: ">", value: leaf.threshold };
    case "LIMIT_UP": {
      const out: Record<string, unknown> = { type: "LIMIT_UP", threshold: leaf.threshold ?? 9.8 };
      if (leaf.st === true) out.st = true;
      return out;
    }
  }
}

/** 表单值 → 规范 ruleType 与 condition 对象（不含顶层 type）。 */
export function toRuleInput(v: RuleFormValues): ConditionPair {
  switch (v.kind) {
    case "PRICE_ABOVE":
    case "PRICE_BELOW":
      return { ruleType: v.kind, condition: { threshold: v.threshold } };
    case "PRICE_RANGE":
      return { ruleType: "PRICE_RANGE", condition: { low: v.low, high: v.high } };
    case "PCT_CHANGE": {
      const condition: Record<string, unknown> = { threshold: v.threshold };
      if (v.direction) condition.direction = v.direction;
      return { ruleType: "PCT_CHANGE", condition };
    }
    case "VOLUME_ABOVE":
      return { ruleType: "INDICATOR", condition: { indicator: "VOLUME", op: ">", value: v.value } };
    case "VOLUME_BELOW":
      return { ruleType: "INDICATOR", condition: { indicator: "VOLUME", op: "<", value: v.value } };
    case "AMOUNT_ABOVE":
      return { ruleType: "INDICATOR", condition: { indicator: "AMOUNT", op: ">", value: v.value } };
    case "PCT_RANGE": {
      const condition: Record<string, unknown> = {
        indicator: "PCT_RANGE",
        low_pct: v.lowPct,
        high_pct: v.highPct,
      };
      if (v.direction) condition.direction = v.direction;
      return { ruleType: "INDICATOR", condition };
    }
    case "AMPLITUDE_ABOVE":
      return { ruleType: "INDICATOR", condition: { indicator: "AMPLITUDE", op: ">", value: v.threshold } };
    case "LIMIT_UP": {
      const condition: Record<string, unknown> = { indicator: "LIMIT_UP", threshold: v.threshold ?? 9.8 };
      if (v.st === true) condition.st = true;
      return { ruleType: "INDICATOR", condition };
    }
    case "COMPOSITE": {
      const mode = v.compositeMode === "any" ? "any" : "all";
      const items = (v.compositeItems ?? []).map(leafToCondition);
      return { ruleType: "INDICATOR", condition: { indicator: "COMPOSITE", [mode]: items } };
    }
  }
}

function asRecord(v: unknown): Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v) ? (v as Record<string, unknown>) : {};
}

function asNumber(v: unknown): number | undefined {
  return typeof v === "number" && !Number.isNaN(v) ? v : undefined;
}

function asDirection(v: unknown): PctDirection | undefined {
  return v === "up" || v === "down" || v === "both" ? v : undefined;
}

function parseLeaf(raw: unknown): CompositeLeafForm | null {
  const c = asRecord(raw);
  const type = typeof c.type === "string" ? c.type : "";
  switch (type) {
    case "PRICE_ABOVE":
    case "PRICE_BELOW":
      return { kind: type, threshold: asNumber(c.threshold) };
    case "PRICE_RANGE":
      return { kind: "PRICE_RANGE", low: asNumber(c.low), high: asNumber(c.high) };
    case "PCT_CHANGE":
      return { kind: "PCT_CHANGE", threshold: asNumber(c.threshold), direction: asDirection(c.direction) };
    case "VOLUME_ABOVE":
    case "VOLUME_BELOW":
    case "AMOUNT_ABOVE":
      return { kind: type, value: asNumber(c.threshold) };
    case "PCT_RANGE":
      return {
        kind: "PCT_RANGE",
        lowPct: asNumber(c.low_pct),
        highPct: asNumber(c.high_pct),
        direction: asDirection(c.direction),
      };
    case "AMPLITUDE":
      return { kind: "AMPLITUDE_ABOVE", threshold: asNumber(c.value) };
    case "LIMIT_UP":
      return { kind: "LIMIT_UP", threshold: asNumber(c.threshold), st: c.st === true ? true : undefined };
    default:
      return null;
  }
}

function parseCompositeItems(raw: unknown): CompositeLeafForm[] {
  if (!Array.isArray(raw)) return [];
  const leaves: CompositeLeafForm[] = [];
  for (const item of raw) {
    const c = asRecord(item);
    if ("all" in c || "any" in c) {
      leaves.push(...parseCompositeItems(Array.isArray(c.all) ? c.all : c.any));
      continue;
    }
    const leaf = parseLeaf(c);
    if (leaf) leaves.push(leaf);
  }
  return leaves;
}

/** 提取规则绑定的规范端点 ID 列表（仅消费规范字段 endpointIds）。 */
export function parseRuleEndpointIds(rule: AlertRule): string[] {
  if (!Array.isArray(rule.endpointIds)) return [];
  return rule.endpointIds.filter((id): id is string => typeof id === "string" && id.trim().length > 0);
}

/** 既有 AlertRule → 表单回显值（严格基于规范 INDICATOR 形态，不含旧顶层分支）。 */
export function parseRuleToForm(rule: AlertRule): RuleFormValues {
  const base: RuleFormValues = {
    market: rule.market,
    symbol: rule.symbol,
    kind: "PRICE_ABOVE",
    cooldownSec: rule.cooldownSec,
    endpointIds: parseRuleEndpointIds(rule),
  };
  let cond: Record<string, unknown> = {};
  try {
    cond = asRecord(JSON.parse(rule.condition));
  } catch {
    cond = {};
  }
  if (rule.ruleType === "PRICE_ABOVE" || rule.ruleType === "PRICE_BELOW") {
    return { ...base, kind: rule.ruleType, threshold: asNumber(cond.threshold) };
  }
  if (rule.ruleType === "PRICE_RANGE") {
    return { ...base, kind: "PRICE_RANGE", low: asNumber(cond.low), high: asNumber(cond.high) };
  }
  if (rule.ruleType === "PCT_CHANGE") {
    return { ...base, kind: "PCT_CHANGE", threshold: asNumber(cond.threshold), direction: asDirection(cond.direction) };
  }
  if (rule.ruleType === "INDICATOR") {
    switch (cond.indicator) {
      case "VOLUME":
        return { ...base, kind: cond.op === "<" ? "VOLUME_BELOW" : "VOLUME_ABOVE", value: asNumber(cond.value) };
      case "AMOUNT":
        return { ...base, kind: "AMOUNT_ABOVE", value: asNumber(cond.value) };
      case "PCT_RANGE":
        return {
          ...base,
          kind: "PCT_RANGE",
          lowPct: asNumber(cond.low_pct),
          highPct: asNumber(cond.high_pct),
          direction: asDirection(cond.direction),
        };
      case "AMPLITUDE":
        return { ...base, kind: "AMPLITUDE_ABOVE", threshold: asNumber(cond.value) };
      case "LIMIT_UP":
        return {
          ...base,
          kind: "LIMIT_UP",
          threshold: asNumber(cond.threshold),
          st: cond.st === true ? true : undefined,
        };
      case "COMPOSITE": {
        const mode = "any" in cond ? "any" : "all";
        return {
          ...base,
          kind: "COMPOSITE",
          compositeMode: mode,
          compositeItems: parseCompositeItems(mode === "any" ? cond.any : cond.all),
        };
      }
      default:
        break;
    }
  }
  return { ...base, kind: "PRICE_ABOVE", threshold: asNumber(cond.threshold) };
}

/** 表单值 → 规则创建/更新入参（仅提交规范字段 endpointIds）。 */
export function buildRulePayload(values: RuleFormValues, editing?: AlertRule | null): AlertRule {
  const { ruleType, condition } = toRuleInput(values);
  const endpointIds = (values.endpointIds ?? []).map((id) => id.trim()).filter(Boolean);
  return {
    ...(editing?.id ? { id: editing.id } : {}),
    market: values.market,
    symbol: values.symbol.trim(),
    ruleType,
    condition: JSON.stringify(condition),
    cooldownSec: values.cooldownSec ?? editing?.cooldownSec ?? 60,
    status: editing?.status ?? 1,
    ...(editing?.version != null ? { version: editing.version } : {}),
    endpointIds,
  };
}

/** 将规则列表类型列格式化为中文标签（避免直接渲染原始 "INDICATOR"）。 */
export function formatRuleTypeLabel(rule: AlertRule): string {
  if (rule.ruleType === "INDICATOR") {
    const parsed = parseRuleToForm(rule);
    return RULE_TYPE_LABELS[parsed.kind] ?? ruleTypeLabel(rule.ruleType);
  }
  return ruleTypeLabel(rule.ruleType);
}

function mapCompositeAmplitudeForDisplay(node: unknown): unknown {
  if (Array.isArray(node)) return node.map(mapCompositeAmplitudeForDisplay);
  if (typeof node !== "object" || node === null) return node;
  const obj = node as Record<string, unknown>;
  if (obj.type === "AMPLITUDE") return { ...obj, type: "AMPLITUDE_ABOVE" };
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(obj)) out[k] = mapCompositeAmplitudeForDisplay(v);
  return out;
}

/** 规则条件中文化：统一委托 @hq/shared describeRule。 */
export function describeRuleCondition(rule: AlertRule): string {
  if (rule.ruleType === "INDICATOR" && rule.condition.includes('"COMPOSITE"')) {
    try {
      const normalized = mapCompositeAmplitudeForDisplay(JSON.parse(rule.condition));
      return describeRule({ ruleType: rule.ruleType, condition: JSON.stringify(normalized) });
    } catch {
      return describeRule(rule);
    }
  }
  return describeRule(rule);
}

/** 规则 → Dry-Run 试跑入参。 */
export function buildDryRunInput(rule: AlertRule): DryRunRuleInput {
  return { market: rule.market, symbol: rule.symbol, ruleType: rule.ruleType, condition: rule.condition };
}

export interface SymbolOption {
  value: string;
  label: string;
}

/** 搜索结果 → AutoComplete 选项（统一去市场前缀并去重）。 */
export function toSymbolOptions(items: readonly QuoteSearchItem[]): SymbolOption[] {
  const seen = new Set<string>();
  const out: SymbolOption[] = [];
  for (const item of items) {
    const value = stripMarketPrefix(item.code ?? item.symbol ?? "");
    if (!value || seen.has(value)) continue;
    seen.add(value);
    out.push({ value, label: item.name ? `${value} ${item.name}` : value });
  }
  return out;
}

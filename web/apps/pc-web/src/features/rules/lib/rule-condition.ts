import { type AlertRule, type DryRunRuleInput, describeCondition, type QuoteSearchItem } from "@hq/shared";

/** 表单可选的全部实时规则条件类型（docs/14 P1-2 + ADR-042 schema v2）。 */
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

/** 规则创建/更新入参：在既有 AlertRule 契约上向后兼容附带规则级多端点绑定字段。 */
export interface RulePayload extends AlertRule {
  endpointIds?: string[];
  endpointIdsJson?: string;
}

interface ConditionPair {
  ruleType: string;
  condition: Record<string, unknown>;
}

function leafToCondition(leaf: CompositeLeafForm): Record<string, unknown> {
  const kind = leaf.kind;
  switch (kind) {
    case "PRICE_ABOVE":
    case "PRICE_BELOW":
      return { type: kind, threshold: leaf.threshold };
    case "PRICE_RANGE":
      return { type: kind, low: leaf.low, high: leaf.high };
    case "PCT_CHANGE": {
      const out: Record<string, unknown> = { type: kind, threshold: leaf.threshold };
      if (leaf.direction) out.direction = leaf.direction;
      return out;
    }
    case "VOLUME_ABOVE":
    case "VOLUME_BELOW":
      return { type: kind, threshold: leaf.value };
    case "AMOUNT_ABOVE":
      return { type: kind, threshold: leaf.value };
    case "PCT_RANGE": {
      const out: Record<string, unknown> = { type: kind, low_pct: leaf.lowPct, high_pct: leaf.highPct };
      if (leaf.direction) out.direction = leaf.direction;
      return out;
    }
    case "AMPLITUDE_ABOVE":
      return { type: kind, threshold: leaf.threshold };
    case "LIMIT_UP": {
      const out: Record<string, unknown> = { type: kind, threshold: leaf.threshold ?? 9.8 };
      if (leaf.st === true) out.st = true;
      return out;
    }
  }
}

/** 表单值 → 后端 ruleType + condition JSON（不含 type 顶层字段，RuleMsg.ruleType 为准）。 */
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
      return {
        ruleType: "INDICATOR",
        condition: { indicator: "AMPLITUDE", op: ">", value: v.threshold },
      };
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
      return { kind: type, value: asNumber(c.threshold) };
    case "AMOUNT_ABOVE":
      return { kind: "AMOUNT_ABOVE", value: asNumber(c.threshold) };
    case "PCT_RANGE":
      return {
        kind: "PCT_RANGE",
        lowPct: asNumber(c.low_pct),
        highPct: asNumber(c.high_pct),
        direction: asDirection(c.direction),
      };
    case "AMPLITUDE_ABOVE":
      return { kind: "AMPLITUDE_ABOVE", threshold: asNumber(c.threshold ?? c.value) };
    case "LIMIT_UP":
      return {
        kind: "LIMIT_UP",
        threshold: asNumber(c.threshold ?? c.value),
        st: c.st === true ? true : undefined,
      };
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
      // 兼容嵌套组合（最大深度 2）：编辑表单展平为叶子列表，避免丢失已有条件。
      leaves.push(...parseCompositeItems(Array.isArray(c.all) ? c.all : c.any));
      continue;
    }
    const leaf = parseLeaf(c);
    if (leaf) leaves.push(leaf);
  }
  return leaves;
}

/** 既有 AlertRule → 表单值（所有条件类型可无损/可编辑回显）。 */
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
  const ruleType = rule.ruleType;
  if (ruleType === "PRICE_ABOVE" || ruleType === "PRICE_BELOW") {
    return { ...base, kind: ruleType, threshold: asNumber(cond.threshold) };
  }
  if (ruleType === "PRICE_RANGE") {
    return { ...base, kind: "PRICE_RANGE", low: asNumber(cond.low), high: asNumber(cond.high) };
  }
  if (ruleType === "PCT_CHANGE") {
    return {
      ...base,
      kind: "PCT_CHANGE",
      threshold: asNumber(cond.threshold),
      direction: asDirection(cond.direction),
    };
  }
  if (ruleType === "AMPLITUDE_ABOVE") {
    return { ...base, kind: "AMPLITUDE_ABOVE", threshold: asNumber(cond.threshold ?? cond.value) };
  }
  if (ruleType === "LIMIT_UP") {
    return {
      ...base,
      kind: "LIMIT_UP",
      threshold: asNumber(cond.threshold ?? cond.value),
      st: cond.st === true ? true : undefined,
    };
  }
  if (ruleType === "INDICATOR") {
    const indicator = typeof cond.indicator === "string" ? cond.indicator : "";
    if (indicator === "VOLUME") {
      return {
        ...base,
        kind: cond.op === "<" ? "VOLUME_BELOW" : "VOLUME_ABOVE",
        value: asNumber(cond.value),
      };
    }
    if (indicator === "AMOUNT") {
      return { ...base, kind: "AMOUNT_ABOVE", value: asNumber(cond.value) };
    }
    if (indicator === "PCT_RANGE") {
      return {
        ...base,
        kind: "PCT_RANGE",
        lowPct: asNumber(cond.low_pct),
        highPct: asNumber(cond.high_pct),
        direction: asDirection(cond.direction),
      };
    }
    if (indicator === "AMPLITUDE") {
      return { ...base, kind: "AMPLITUDE_ABOVE", threshold: asNumber(cond.value ?? cond.threshold) };
    }
    if (indicator === "LIMIT_UP") {
      return {
        ...base,
        kind: "LIMIT_UP",
        threshold: asNumber(cond.threshold ?? cond.value),
        st: cond.st === true ? true : undefined,
      };
    }
    if (indicator === "COMPOSITE") {
      const mode = "any" in cond ? "any" : "all";
      return {
        ...base,
        kind: "COMPOSITE",
        compositeMode: mode,
        compositeItems: parseCompositeItems(mode === "any" ? cond.any : cond.all),
      };
    }
  }
  return { ...base, kind: "PRICE_ABOVE", threshold: asNumber(cond.threshold) };
}

/** 解析规则绑定的多端点 ID（优先 endpointIdsJson，兼容后端直接返回 endpointIds 数组）。 */
export function parseRuleEndpointIds(rule: AlertRule): string[] {
  const ext = rule as RulePayload;
  if (Array.isArray(ext.endpointIds)) {
    return ext.endpointIds.filter((id): id is string => typeof id === "string" && id.trim().length > 0);
  }
  if (typeof ext.endpointIdsJson === "string" && ext.endpointIdsJson.trim()) {
    try {
      const arr: unknown = JSON.parse(ext.endpointIdsJson);
      if (Array.isArray(arr)) {
        return arr.filter((id): id is string => typeof id === "string" && id.trim().length > 0);
      }
    } catch {
      return [];
    }
  }
  return [];
}

/** 表单值 → 创建/更新 API 入参（包含多端点绑定，同时透传 endpointIds 与 endpointIdsJson 兼容后端实现）。 */
export function buildRulePayload(values: RuleFormValues, editing?: AlertRule | null): RulePayload {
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
    endpointIdsJson: JSON.stringify(endpointIds),
  };
}

/** 规则条件中文化：兼容 INDICATOR 包装的振幅/涨停条件，未知形状回退原文。 */
export function describeRuleCondition(rule: AlertRule): string {
  let cond: Record<string, unknown>;
  try {
    cond = asRecord(JSON.parse(rule.condition));
  } catch {
    return rule.condition;
  }
  if (rule.ruleType === "INDICATOR") {
    if (cond.indicator === "AMPLITUDE") {
      return describeCondition({ type: "AMPLITUDE_ABOVE", threshold: cond.value ?? cond.threshold });
    }
    if (cond.indicator === "LIMIT_UP") {
      return describeCondition({
        type: "LIMIT_UP",
        threshold: cond.threshold ?? cond.value,
        ...(cond.st === true ? { st: true } : {}),
      });
    }
  }
  return describeCondition({ type: rule.ruleType, ...cond });
}

/** 规则 → Dry-Run 试跑入参（严格对齐冻结契约字段）。 */
export function buildDryRunInput(rule: AlertRule): DryRunRuleInput {
  return {
    market: rule.market,
    symbol: rule.symbol,
    ruleType: rule.ruleType,
    condition: rule.condition,
  };
}

export interface SymbolOption {
  value: string;
  label: string;
}

/** 搜索结果 → AutoComplete 选项（兼容 symbol 带市场前缀与裸 code 两种返回）。 */
export function toSymbolOptions(items: readonly QuoteSearchItem[]): SymbolOption[] {
  const seen = new Set<string>();
  const out: SymbolOption[] = [];
  for (const item of items) {
    const raw = item.code ?? item.symbol ?? "";
    const code = raw.includes(":") ? raw.slice(raw.indexOf(":") + 1) : raw;
    const value = code.trim();
    if (!value || seen.has(value)) continue;
    seen.add(value);
    out.push({ value, label: item.name ? `${value} ${item.name}` : value });
  }
  return out;
}

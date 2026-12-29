// 规则侧条件校验与组合叶子归一化（与 biz-service RuleConditionValidator 对齐，ADR-042 schema v2）。
import { type CondNode, groupChildren, groupKey, isGroupNode } from "./condition-describe";

const MAX_PRICE = 1_000_000;
const MAX_PCT = 100;
const MAX_VOLUME = 1e12;
const MAX_AMOUNT = 1e15;
const MAX_GROUP_DEPTH = 2;
const MAX_GROUP_ITEMS = 10;
const ALLOWED_SESSIONS = new Set(["open", "close", "all"]);
const ALLOWED_DIRS = new Set(["up", "down", "both"]);

function isFiniteNum(v: unknown): v is number {
  return typeof v === "number" && Number.isFinite(v);
}

/** 校验公共叠加字段（once / session / expire_at）。 */
export function validateOverlayFields(node: CondNode): string[] {
  const errs: string[] = [];
  if (node.once !== undefined && typeof node.once !== "boolean") {
    errs.push("once 需为布尔值");
  }
  if (node.session !== undefined && (typeof node.session !== "string" || !ALLOWED_SESSIONS.has(node.session))) {
    errs.push("session 仅支持 open/close/all");
  }
  if (
    node.expire_at !== undefined &&
    (!isFiniteNum(node.expire_at) || !Number.isInteger(node.expire_at) || node.expire_at < 1)
  ) {
    errs.push("expire_at 需为正整数毫秒时间戳");
  }
  return errs;
}

/** 校验 AMPLITUDE_ABOVE（canonical 字段 value，兼容 query 侧 threshold，二者同时给定时必须相等）。 */
export function resolveAmplitudeValue(node: CondNode): { ok: true; value: number } | { ok: false; error: string } {
  const hasVal = node.value !== undefined;
  const hasTh = node.threshold !== undefined;
  if (hasVal && hasTh && node.value !== node.threshold) {
    return { ok: false, error: "振幅/阈值: value 与 threshold 需一致" };
  }
  const v = hasVal ? node.value : node.threshold;
  if (!isFiniteNum(v) || v <= 0 || v > MAX_PCT) {
    return { ok: false, error: "振幅/阈值: 需在 (0, 100] 内" };
  }
  return { ok: true, value: v };
}

/** 校验 LIMIT_UP（canonical 字段 threshold，缺省 9.8；兼容 value 别名；st 需为布尔值）。 */
export function resolveLimitUp(
  node: CondNode,
): { ok: true; threshold: number; st?: boolean } | { ok: false; error: string } {
  if (node.st !== undefined && typeof node.st !== "boolean") {
    return { ok: false, error: "涨停/ST 标记: 需为布尔值" };
  }
  const hasTh = node.threshold !== undefined;
  const hasVal = node.value !== undefined;
  if (hasTh && hasVal && node.threshold !== node.value) {
    return { ok: false, error: "涨停/阈值: threshold 与 value 需一致" };
  }
  const raw = hasTh ? node.threshold : hasVal ? node.value : 9.8;
  if (!isFiniteNum(raw) || raw <= 0 || raw > MAX_PCT) {
    return { ok: false, error: "涨停/阈值: 需在 (0, 100] 内" };
  }
  return { ok: true, threshold: raw, ...(node.st !== undefined ? { st: node.st } : {}) };
}

function validatePctBody(c: CondNode): string[] {
  const errs: string[] = [];
  if (c.limit !== undefined && typeof c.limit !== "boolean") {
    errs.push("涨跌幅/涨跌停标记: 需为布尔值");
  }
  const limitOn = c.limit === true;
  if (c.threshold === undefined) {
    if (!limitOn) errs.push("涨跌幅/阈值: 数值必填");
  } else if (!isFiniteNum(c.threshold) || c.threshold === 0 || Math.abs(c.threshold) > MAX_PCT) {
    errs.push("涨跌幅/阈值: 需非零且绝对值 ≤ 100");
  }
  if (c.direction !== undefined && (typeof c.direction !== "string" || !ALLOWED_DIRS.has(c.direction))) {
    errs.push("涨跌幅/方向: 取值非法");
  }
  const dir = typeof c.direction === "string" ? c.direction : undefined;
  if (isFiniteNum(c.threshold) && c.threshold < 0 && dir === "up") {
    errs.push("涨跌幅: 负阈值与 direction=up 冲突");
  }
  const effectiveDir = isFiniteNum(c.threshold) && c.threshold < 0 ? "down" : dir;
  if (limitOn && effectiveDir !== "up" && effectiveDir !== "down") {
    errs.push("涨跌停预警需明确方向 up/down");
  }
  return errs;
}

function validatePctRangeBody(c: CondNode): string[] {
  const errs: string[] = [];
  const lo = c.low_pct;
  const hi = c.high_pct;
  if (!isFiniteNum(lo) || !isFiniteNum(hi) || lo < -MAX_PCT || hi > MAX_PCT || lo >= hi) {
    errs.push("涨跌幅区间: 需满足 -100 ≤ low_pct < high_pct ≤ 100");
  }
  if (c.direction !== undefined && (typeof c.direction !== "string" || !ALLOWED_DIRS.has(c.direction))) {
    errs.push("涨跌幅区间/方向: 取值非法");
  }
  if (c.direction === "up" && isFiniteNum(hi) && hi <= 0) {
    errs.push("涨跌幅区间: direction=up 需 high_pct > 0");
  }
  if (c.direction === "down" && isFiniteNum(lo) && lo >= 0) {
    errs.push("涨跌幅区间: direction=down 需 low_pct < 0");
  }
  return errs;
}

function validateCompositeLeaf(leaf: CondNode): string[] {
  const type = leaf.type;
  switch (type) {
    case "PRICE_ABOVE":
    case "PRICE_BELOW":
      return isFiniteNum(leaf.threshold) && leaf.threshold > 0 && leaf.threshold <= MAX_PRICE
        ? []
        : ["价格阈值需在 (0, 1000000] 内"];
    case "PRICE_RANGE":
      return isFiniteNum(leaf.low) &&
        isFiniteNum(leaf.high) &&
        leaf.low > 0 &&
        leaf.high <= MAX_PRICE &&
        leaf.low < leaf.high
        ? []
        : ["价格区间: 需满足 0 < low < high ≤ 1000000"];
    case "PCT_CHANGE":
      return validatePctBody(leaf);
    case "VOLUME_ABOVE":
    case "VOLUME_BELOW":
      return isFiniteNum(leaf.threshold) && leaf.threshold > 0 && leaf.threshold <= MAX_VOLUME
        ? []
        : ["成交量阈值非法"];
    case "AMOUNT_ABOVE":
      return isFiniteNum(leaf.threshold) && leaf.threshold > 0 && leaf.threshold <= MAX_AMOUNT
        ? []
        : ["成交额阈值非法"];
    case "PCT_RANGE":
      return validatePctRangeBody(leaf);
    case "AMPLITUDE_ABOVE": {
      const r = resolveAmplitudeValue(leaf);
      return r.ok ? [] : [r.error];
    }
    case "LIMIT_UP": {
      const r = resolveLimitUp(leaf);
      return r.ok ? [] : [r.error];
    }
    default:
      return [`不支持的组合叶子类型: ${String(type)}`];
  }
}

function validateCompositeGroup(node: CondNode, depth: number): string[] {
  const errs: string[] = [];
  if (depth > MAX_GROUP_DEPTH) errs.push(`组合嵌套超过 ${MAX_GROUP_DEPTH} 层`);
  const hasAll = "all" in node;
  const hasAny = "any" in node;
  if (hasAll === hasAny) {
    errs.push("组合条件必须且仅能包含 all 或 any 之一");
    return errs;
  }
  const items = groupChildren(node);
  if (items.length === 0) errs.push("组合条件不能为空");
  if (items.length > MAX_GROUP_ITEMS) errs.push(`单组最多 ${MAX_GROUP_ITEMS} 个条件`);
  for (const child of items) {
    if (typeof child !== "object" || child === null || Array.isArray(child)) {
      errs.push("组合子项必须为对象");
      continue;
    }
    if (isGroupNode(child)) {
      if ("type" in child) errs.push("组合子节点不能同时包含 type");
      errs.push(...validateCompositeGroup(child, depth + 1));
    } else {
      errs.push(...validateCompositeLeaf(child));
    }
  }
  return errs;
}

/** 校验规则侧 ruleType + condition JSON（与 proto/fixtures/conditions/{valid,invalid}_rule.json 一致）。 */
export function validateRuleCondition(ruleType: string, condition: CondNode | string): string[] {
  let c: CondNode;
  if (typeof condition === "string") {
    try {
      const parsed: unknown = JSON.parse(condition);
      if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
        return ["规则条件必须为 JSON 对象"];
      }
      c = parsed as CondNode;
    } catch {
      return ["规则条件不是合法 JSON"];
    }
  } else {
    c = condition;
  }
  if ("type" in c) return ["规则条件顶层不得包含 type"];
  const isComposite = ruleType === "INDICATOR" && c.indicator === "COMPOSITE";
  if (!isComposite && isGroupNode(c)) return ["仅 INDICATOR/COMPOSITE 允许 all/any 组合"];

  const errs = [...validateOverlayFields(c)];
  switch (ruleType) {
    case "PRICE_ABOVE":
    case "PRICE_BELOW":
      if (!isFiniteNum(c.threshold) || c.threshold <= 0 || c.threshold > MAX_PRICE) {
        errs.push("价格阈值需在 (0, 1000000] 内");
      }
      return errs;
    case "PRICE_RANGE":
      if (!isFiniteNum(c.low) || !isFiniteNum(c.high) || c.low <= 0 || c.high > MAX_PRICE || c.low >= c.high) {
        errs.push("价格区间: 最低价需 < 最高价");
      }
      return errs;
    case "PCT_CHANGE":
      return [...errs, ...validatePctBody(c)];
    case "INDICATOR":
      return [...errs, ...validateIndicatorRule(c)];
    default:
      return [`未知规则类型: ${ruleType}`];
  }
}

function validateIndicatorRule(c: CondNode): string[] {
  switch (c.indicator) {
    case "VOLUME":
      if (c.op !== ">" && c.op !== "<") return ["VOLUME 仅支持 > 或 <"];
      return isFiniteNum(c.value) && c.value > 0 && c.value <= MAX_VOLUME ? [] : ["VOLUME 阈值非法"];
    case "AMOUNT":
      if (c.op !== ">") return ["AMOUNT 仅支持 >"];
      return isFiniteNum(c.value) && c.value > 0 && c.value <= MAX_AMOUNT ? [] : ["AMOUNT 阈值非法"];
    case "PCT_RANGE":
      return validatePctRangeBody(c);
    case "AMPLITUDE": {
      if (c.op !== ">") return ["AMPLITUDE 仅支持 >"];
      const r = resolveAmplitudeValue(c);
      return r.ok ? [] : [r.error];
    }
    case "LIMIT_UP": {
      const r = resolveLimitUp(c);
      return r.ok ? [] : [r.error];
    }
    case "COMPOSITE":
      return validateCompositeGroup(c, 1);
    default:
      return [`不支持的实时指标: ${String(c.indicator ?? "")}`];
  }
}

/** 归一化 COMPOSITE 组合条件子树（对齐 AMPLITUDE_ABOVE canonical value 与 LIMIT_UP 默认阈值 9.8）。 */
export function normalizeCompositeChildren(
  node: CondNode,
  depth = 1,
): { ok: true; key: "all" | "any"; children: CondNode[] } | { ok: false; reason: string } {
  if (depth > MAX_GROUP_DEPTH) return { ok: false, reason: `组合嵌套超过 ${MAX_GROUP_DEPTH} 层` };
  if ("all" in node && "any" in node) return { ok: false, reason: "组合条件不能同时包含 all 与 any" };
  const key = groupKey(node);
  const raw = groupChildren(node);
  if (raw.length === 0) return { ok: false, reason: "组合条件不能为空" };
  if (raw.length > MAX_GROUP_ITEMS) return { ok: false, reason: `单组最多 ${MAX_GROUP_ITEMS} 个条件` };

  const out: CondNode[] = [];
  for (const child of raw) {
    if (isGroupNode(child)) {
      const sub = normalizeCompositeChildren(child, depth + 1);
      if (!sub.ok) return sub;
      out.push({ [sub.key]: sub.children });
      continue;
    }
    const leafErrs = validateCompositeLeaf(child);
    if (leafErrs.length > 0) return { ok: false, reason: leafErrs[0] ?? "组合条件叶子非法" };
    if (child.type === "AMPLITUDE_ABOVE") {
      const amp = resolveAmplitudeValue(child);
      if (!amp.ok) return { ok: false, reason: amp.error };
      out.push({ type: "AMPLITUDE_ABOVE", value: amp.value });
    } else if (child.type === "LIMIT_UP") {
      const lu = resolveLimitUp(child);
      if (!lu.ok) return { ok: false, reason: lu.error };
      out.push({ type: "LIMIT_UP", threshold: lu.threshold, ...(lu.st !== undefined ? { st: lu.st } : {}) });
    } else {
      out.push(child);
    }
  }
  return { ok: true, key, children: out };
}

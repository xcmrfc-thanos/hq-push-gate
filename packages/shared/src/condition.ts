// 条件 schema v2（ADR-042）：编排器 / 规则表 / 结果预览 / 订阅映射共用的纯函数。
import type { AIMeta, AlertRule } from "./contract";
import { fmtVol } from "./format";

/** 条件节点：叶子 {type, ...fields} 或组合 {all:[...]} / {any:[...]} */
export type CondNode = Record<string, unknown>;
export type GroupKey = "all" | "any";

const DEFAULT_MAX_DEPTH = 2;
const DEFAULT_MAX_ITEMS = 10;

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

export function groupLimits(meta: AIMeta): { maxDepth: number; maxItems: number } {
  return {
    maxDepth: meta.groups?.max_depth ?? DEFAULT_MAX_DEPTH,
    maxItems: meta.groups?.max_items ?? DEFAULT_MAX_ITEMS,
  };
}

/** 白名单校验（与 ai-query 服务端口径一致）；返回中文错误列表，空数组表示通过。 */
export function validateCondition(node: CondNode, meta: AIMeta, depth = 1): string[] {
  const { maxDepth, maxItems } = groupLimits(meta);
  if (isGroupNode(node)) {
    const children = groupChildren(node);
    const errs: string[] = [];
    if (depth > maxDepth) errs.push(`组合嵌套超过 ${maxDepth} 层`);
    if (children.length === 0) errs.push("组合条件不能为空");
    if (children.length > maxItems) errs.push(`单组最多 ${maxItems} 个条件`);
    for (const c of children) errs.push(...validateCondition(c, meta, depth + 1));
    return errs;
  }
  const tm = meta.query_types.find((t) => t.type === node.type);
  if (!tm) return [`未知条件类型: ${String(node.type)}`];
  const errs: string[] = [];
  for (const f of tm.fields) {
    const v = node[f.name];
    const label = `${tm.label}/${f.label}`;
    if (f.type === "float") {
      if (typeof v !== "number" || Number.isNaN(v)) {
        errs.push(`${label}: 数值必填`);
        continue;
      }
      if (f.ne !== undefined && v === f.ne) errs.push(`${label}: 不能为 ${f.ne}`);
      if (f.gt !== undefined && v <= f.gt) errs.push(`${label}: 需 > ${f.gt}`);
      if (f.ale !== undefined && Math.abs(v) > f.ale) errs.push(`${label}: 绝对值需 ≤ ${f.ale}`);
      if (f.le !== undefined && v > f.le) errs.push(`${label}: 需 ≤ ${f.le}`);
    } else if (f.type === "enum" && v !== undefined && !f.values?.includes(String(v))) {
      errs.push(`${label}: 取值非法`);
    }
  }
  if (node.type === "PCT_CHANGE" && node.limit === true && node.direction !== "up" && node.direction !== "down") {
    errs.push("涨跌停预警需明确方向 up/down");
  }
  return errs;
}

/** 查询条件 → 规则创建入参（单票订阅，B26）。
 * VOLUME_ABOVE 映射 INDICATOR/{"indicator":"VOLUME","op":">","value":threshold}；
 * 组合条件（all/any）规则侧扁平不支持订阅，返回 ok:false。 */
export function conditionToRuleInput(
  condition: CondNode,
  market: string,
  symbol: string,
  cooldownSec = 60,
): { ok: true; rule: AlertRule } | { ok: false; reason: string } {
  if (isGroupNode(condition)) {
    return { ok: false, reason: "组合条件暂不支持订阅，请对单一条件创建规则" };
  }
  const type = condition.type;
  if (typeof type !== "string") return { ok: false, reason: "条件缺少 type" };
  const ruleCond: Record<string, unknown> = { ...condition };
  delete ruleCond.type;
  let ruleType = type;
  if (type === "VOLUME_ABOVE") {
    const t = ruleCond.threshold;
    if (typeof t !== "number" || !(t > 0)) return { ok: false, reason: "成交量阈值非法" };
    delete ruleCond.threshold;
    ruleType = "INDICATOR";
    ruleCond.indicator = "VOLUME";
    ruleCond.op = ">";
    ruleCond.value = t;
  }
  return {
    ok: true,
    rule: { market, symbol, ruleType, condition: JSON.stringify(ruleCond), cooldownSec, status: 1 },
  };
}

/** 条件中文化（输入为对象或 JSON 字符串）。未知形状回退原文，绝不抛错——展示层不阻塞业务。 */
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

function describeNode(node: CondNode): string {
  if (isGroupNode(node)) {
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
    case "INDICATOR":
      if (node.indicator === "VOLUME") return `累计成交量 > ${fmtVol(num("value"))}`;
      return `${String(node.indicator ?? "指标")} ${String(node.op ?? ">")} ${num("value")}`;
    default:
      return typeof node.type === "string" ? `${node.type}（未知条件）` : "未知条件";
  }
}

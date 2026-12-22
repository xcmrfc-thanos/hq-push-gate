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

const DAILY_INDICATOR_TYPES = new Set([
  "MA_BULL",
  "MACD_GOLDEN",
  "RSI_BELOW",
  "RSI_ABOVE",
  "NEW_HIGH",
  "CONSEC_UP",
  "ABOVE_MA",
  "VOL_RATIO_ABOVE",
  "CONSEC_DOWN",
  "MACD_DEATH",
]);

export function isUnknownCondition(n: unknown): boolean {
  return typeof n === "object" && n !== null && (n as CondNode).type === "UNKNOWN";
}

/** 是否包含仅在日频宽表/策略雷达执行的指标节点（Flink 实时单票规则不支持此类节点）。 */
export function hasDailyIndicator(node: unknown): boolean {
  if (typeof node !== "object" || node === null) return false;
  const c = node as CondNode;
  if (isGroupNode(c)) return groupChildren(c).some(hasDailyIndicator);
  return typeof c.type === "string" && DAILY_INDICATOR_TYPES.has(c.type);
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
      if (f.ge !== undefined && v < f.ge) errs.push(`${label}: 需 ≥ ${f.ge}`);
      if (f.ale !== undefined && Math.abs(v) > f.ale) errs.push(`${label}: 绝对值需 ≤ ${f.ale}`);
      if (f.le !== undefined && v > f.le) errs.push(`${label}: 需 ≤ ${f.le}`);
    } else if (f.type === "enum" && v !== undefined && !f.values?.includes(String(v))) {
      errs.push(`${label}: 取值非法`);
    }
  }
  if (
    node.type === "PRICE_RANGE" &&
    typeof node.low === "number" &&
    typeof node.high === "number" &&
    node.low >= node.high
  ) {
    errs.push("价格区间: 最低价需 < 最高价");
  }
  if (
    node.type === "PCT_RANGE" &&
    typeof node.low_pct === "number" &&
    typeof node.high_pct === "number" &&
    node.low_pct >= node.high_pct
  ) {
    errs.push("涨跌幅区间: 最低涨跌幅需 < 最高涨跌幅");
  }
  if (node.type === "PCT_CHANGE" && node.limit === true && node.direction !== "up" && node.direction !== "down") {
    errs.push("涨跌停预警需明确方向 up/down");
  }
  if (errs.length === 0) errs.push(...validateExtendedCondition(node));
  return errs;
}

/** 6 类新增条件的语义校验（字段元数据未覆盖时兜底，与 ai-query / biz 口径一致）。 */
function validateExtendedCondition(node: CondNode): string[] {
  const errs: string[] = [];
  switch (node.type) {
    case "ABOVE_MA": {
      if (node.period !== undefined) {
        const p = typeof node.period === "string" ? Number(node.period) : node.period;
        if (typeof p !== "number" || !Number.isInteger(p) || ![5, 10, 20, 60].includes(p)) {
          errs.push("站上均线/周期: 仅支持 5/10/20/60");
        }
      }
      break;
    }
    case "VOL_RATIO_ABOVE":
    case "AMPLITUDE_ABOVE": {
      const v = node.threshold;
      if (typeof v !== "number" || Number.isNaN(v) || v <= 0 || v > 100) {
        errs.push(`${node.type === "VOL_RATIO_ABOVE" ? "量比" : "振幅"}/阈值: 需在 (0, 100] 内`);
      }
      break;
    }
    case "CONSEC_DOWN": {
      const d = typeof node.days === "string" ? Number(node.days) : node.days;
      if (typeof d !== "number" || !Number.isInteger(d) || d < 2 || d > 20) {
        errs.push("连续下跌天数/天数: 需为 2~20 的整数");
      }
      break;
    }
    case "LIMIT_UP": {
      const v = node.threshold ?? node.value;
      if (v !== undefined) {
        if (typeof v !== "number" || Number.isNaN(v) || v <= 0 || v > 100) {
          errs.push("涨停/阈值: 需在 (0, 100] 内");
        }
      }
      if (node.threshold !== undefined && node.value !== undefined && node.threshold !== node.value) {
        errs.push("涨停/阈值: threshold 与 value 需一致");
      }
      if (node.st !== undefined && typeof node.st !== "boolean") {
        errs.push("涨停/ST 标记: 需为布尔值");
      }
      break;
    }
    default:
      break;
  }
  return errs;
}

/** 查询条件 → 规则创建入参（单票订阅，ADR-042 + docs/14 P1-2）。
 * 支持全部 8 种筛选叶子与组合条件（all/any → INDICATOR/COMPOSITE）。 */
export function conditionToRuleInput(
  condition: CondNode,
  market: string,
  symbol: string,
  cooldownSec = 60,
): { ok: true; rule: AlertRule } | { ok: false; reason: string } {
  if (isUnknownCondition(condition)) {
    return { ok: false, reason: "解释型问答不支持创建订阅规则" };
  }
  if (hasDailyIndicator(condition)) {
    return { ok: false, reason: "含日频技术指标的条件请点击「保存为策略雷达」进行全市场监听" };
  }
  if (isGroupNode(condition)) {
    const key = groupKey(condition);
    const children = groupChildren(condition);
    if (children.length === 0) {
      return { ok: false, reason: "组合条件不能为空" };
    }
    return {
      ok: true,
      rule: {
        market,
        symbol,
        ruleType: "INDICATOR",
        condition: JSON.stringify({ indicator: "COMPOSITE", [key]: children }),
        cooldownSec,
        status: 1,
      },
    };
  }
  const type = condition.type;
  if (typeof type !== "string") return { ok: false, reason: "条件缺少 type" };
  const ruleCond: Record<string, unknown> = { ...condition };
  delete ruleCond.type;
  let ruleType = type;
  if (type === "VOLUME_ABOVE" || type === "VOLUME_BELOW") {
    const t = ruleCond.threshold;
    if (typeof t !== "number" || !(t > 0)) return { ok: false, reason: "成交量阈值非法" };
    delete ruleCond.threshold;
    ruleType = "INDICATOR";
    ruleCond.indicator = "VOLUME";
    ruleCond.op = type === "VOLUME_ABOVE" ? ">" : "<";
    ruleCond.value = t;
  } else if (type === "AMOUNT_ABOVE") {
    const t = ruleCond.threshold;
    if (typeof t !== "number" || !(t > 0)) return { ok: false, reason: "成交额阈值非法" };
    delete ruleCond.threshold;
    ruleType = "INDICATOR";
    ruleCond.indicator = "AMOUNT";
    ruleCond.op = ">";
    ruleCond.value = t;
  } else if (type === "PCT_RANGE") {
    const lo = ruleCond.low_pct;
    const hi = ruleCond.high_pct;
    if (typeof lo !== "number" || typeof hi !== "number" || lo >= hi) {
      return { ok: false, reason: "涨跌幅区间参数非法" };
    }
    ruleType = "INDICATOR";
    ruleCond.indicator = "PCT_RANGE";
  } else if (type === "AMPLITUDE_ABOVE") {
    const t = ruleCond.threshold;
    if (typeof t !== "number" || !(t > 0) || t > 100) return { ok: false, reason: "振幅阈值非法" };
    delete ruleCond.threshold;
    ruleType = "INDICATOR";
    ruleCond.indicator = "AMPLITUDE";
    ruleCond.op = ">";
    ruleCond.value = t;
  } else if (type === "LIMIT_UP") {
    if (ruleCond.st !== undefined && typeof ruleCond.st !== "boolean") {
      return { ok: false, reason: "涨停 ST 标记非法" };
    }
    const hasTh = ruleCond.threshold !== undefined;
    const hasVal = ruleCond.value !== undefined;
    if (hasTh && hasVal && ruleCond.threshold !== ruleCond.value) {
      return { ok: false, reason: "涨停阈值 threshold 与 value 不一致" };
    }
    const t = hasTh ? ruleCond.threshold : hasVal ? ruleCond.value : 9.8;
    if (typeof t !== "number" || Number.isNaN(t) || !(t > 0) || t > 100) {
      return { ok: false, reason: "涨停阈值非法" };
    }
    delete ruleCond.threshold;
    delete ruleCond.value;
    delete ruleCond.op;
    ruleType = "INDICATOR";
    ruleCond.indicator = "LIMIT_UP";
    ruleCond.threshold = t;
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
    case "AMPLITUDE_ABOVE":
      return `振幅 ≥ ${num("threshold")}%`;
    case "CONSEC_DOWN":
      return `连跌 ≥ ${num("days")} 天`;
    case "MACD_DEATH":
      return "MACD 死叉";
    case "LIMIT_UP": {
      const t = num("threshold") || num("value");
      return t > 0 ? `涨停（阈值 ${t}%）` : "涨停";
    }
    case "INDICATOR":
      if (node.indicator === "VOLUME") {
        return `累计成交量 ${String(node.op ?? ">")} ${fmtVol(num("value"))}`;
      }
      if (node.indicator === "AMOUNT") {
        return `累计成交额 ${String(node.op ?? ">")} ${fmtVol(num("value"))} 元`;
      }
      if (node.indicator === "PCT_RANGE") {
        return `${num("low_pct")}% ≤ 涨跌幅 ≤ ${num("high_pct")}%`;
      }
      if (node.indicator === "COMPOSITE" && isGroupNode(node)) {
        const joiner = groupKey(node) === "all" ? " 且 " : " 或 ";
        return groupChildren(node).map(describeNode).join(joiner);
      }
      return `${String(node.indicator ?? "指标")} ${String(node.op ?? ">")} ${num("value")}`;
    default:
      if (node.indicator === "COMPOSITE" && isGroupNode(node)) {
        const joiner = groupKey(node) === "all" ? " 且 " : " 或 ";
        return groupChildren(node).map(describeNode).join(joiner);
      }
      return typeof node.type === "string" ? `${node.type}（未知条件）` : "未知条件";
  }
}

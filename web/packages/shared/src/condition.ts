// 条件 schema v2（ADR-042）：编排器 / 规则表 / 结果预览 / 订阅映射共用的纯函数。
import {
  type CondNode,
  describeCondition,
  describeRule,
  type GroupKey,
  groupChildren,
  groupKey,
  isGroupNode,
  RULE_TYPE_LABELS,
  ruleTypeLabel,
} from "./condition-describe";
import type { AIMeta } from "./contracts/ai";
import type { AlertRule } from "./contracts/alerts";
import {
  normalizeCompositeChildren,
  resolveAmplitudeValue,
  resolveLimitUp,
  validateOverlayFields,
  validateRuleCondition,
} from "./rule-condition-validator";

export {
  type CondNode,
  describeCondition,
  describeRule,
  type GroupKey,
  groupChildren,
  groupKey,
  isGroupNode,
  RULE_TYPE_LABELS,
  ruleTypeLabel,
  validateRuleCondition,
};

const DEFAULT_MAX_DEPTH = 2;
const DEFAULT_MAX_ITEMS = 10;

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
    const errs: string[] = [];
    if ("type" in node) errs.push("组合节点不能同时包含 type");
    if ("all" in node && "any" in node) errs.push("组合节点不能同时包含 all 与 any");
    const children = groupChildren(node);
    if (depth > maxDepth) errs.push(`组合嵌套超过 ${maxDepth} 层`);
    if (children.length === 0) errs.push("组合条件不能为空");
    if (children.length > maxItems) errs.push(`单组最多 ${maxItems} 个条件`);
    for (const c of children) errs.push(...validateCondition(c, meta, depth + 1));
    return errs;
  }
  const tm = meta.query_types.find((t) => t.type === node.type);
  if (!tm) return [`未知条件类型: ${String(node.type)}`];

  const errs: string[] = [...validateOverlayFields(node)];
  for (const f of tm.fields) {
    // AMPLITUDE_ABOVE 兼容 canonical value 与 query threshold，交由扩展校验统一判定
    if (node.type === "AMPLITUDE_ABOVE" && f.name === "threshold" && node.value !== undefined) {
      continue;
    }
    const v = node[f.name];
    const label = `${tm.label}/${f.label}`;
    if (f.type === "float") {
      if (v === undefined) {
        if (f.required === false) continue;
        errs.push(`${label}: 数值必填`);
        continue;
      }
      if (typeof v !== "number" || !Number.isFinite(v)) {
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
    } else if (f.type === "bool" && v !== undefined && typeof v !== "boolean") {
      errs.push(`${label}: 需为布尔值`);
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
  if (node.type === "PCT_CHANGE") {
    if (typeof node.threshold === "number" && node.threshold < 0 && node.direction === "up") {
      errs.push("涨跌幅: 负阈值与 direction=up 冲突");
    }
    const effectiveDir =
      typeof node.threshold === "number" && node.threshold < 0 ? "down" : (node.direction as string | undefined);
    if (node.limit === true && effectiveDir !== "up" && effectiveDir !== "down") {
      errs.push("涨跌停预警需明确方向 up/down");
    }
  }
  if (errs.length === 0) errs.push(...validateExtendedCondition(node));
  return errs;
}

/** 扩展条件与整数天数语义校验（字段元数据未覆盖时兜底，与 ai-query / biz 口径一致）。 */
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
    case "VOL_RATIO_ABOVE": {
      const v = node.threshold;
      if (typeof v !== "number" || !Number.isFinite(v) || v <= 0 || v > 100) {
        errs.push("量比/阈值: 需在 (0, 100] 内");
      }
      break;
    }
    case "AMPLITUDE_ABOVE": {
      const r = resolveAmplitudeValue(node);
      if (!r.ok) errs.push(r.error);
      break;
    }
    case "CONSEC_UP":
    case "CONSEC_DOWN": {
      const d = typeof node.days === "string" ? Number(node.days) : node.days;
      if (typeof d !== "number" || !Number.isInteger(d) || d < 2 || d > 20) {
        errs.push(`${node.type === "CONSEC_UP" ? "连续上涨天数" : "连续下跌天数"}/天数: 需为 2~20 的整数`);
      }
      break;
    }
    case "LIMIT_UP": {
      const r = resolveLimitUp(node);
      if (!r.ok) errs.push(r.error);
      break;
    }
    default:
      break;
  }
  return errs;
}

/** 查询条件 → 规则创建入参（单票订阅，ADR-042）。
 * 支持全部实时筛选叶子与组合条件（all/any → INDICATOR/COMPOSITE）。 */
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
    const normalized = normalizeCompositeChildren(condition);
    if (!normalized.ok) return normalized;
    return {
      ok: true,
      rule: {
        market,
        symbol,
        ruleType: "INDICATOR",
        condition: JSON.stringify({ indicator: "COMPOSITE", [normalized.key]: normalized.children }),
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
    const amp = resolveAmplitudeValue(ruleCond);
    if (!amp.ok) return { ok: false, reason: amp.error };
    delete ruleCond.threshold;
    ruleType = "INDICATOR";
    ruleCond.indicator = "AMPLITUDE";
    ruleCond.op = ">";
    ruleCond.value = amp.value;
  } else if (type === "LIMIT_UP") {
    const lu = resolveLimitUp(ruleCond);
    if (!lu.ok) return { ok: false, reason: lu.error };
    delete ruleCond.threshold;
    delete ruleCond.value;
    delete ruleCond.op;
    ruleType = "INDICATOR";
    ruleCond.indicator = "LIMIT_UP";
    ruleCond.threshold = lu.threshold;
    if (lu.st !== undefined) ruleCond.st = lu.st;
  }
  return {
    ok: true,
    rule: { market, symbol, ruleType, condition: JSON.stringify(ruleCond), cooldownSec, status: 1 },
  };
}

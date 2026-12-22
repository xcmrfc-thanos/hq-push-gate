import type { AlertRule } from "@hq/shared";

export type AlertDirection = "above" | "below";
export type PriceAlertLineDirection = AlertDirection | "range_low" | "range_high";

export interface PriceAlertLine {
  id: string;
  ruleId: string;
  price: number;
  direction: PriceAlertLineDirection;
  ruleType: string;
  /** 完整标注（含方向与阈值），用于图表水平线与页面图例。 */
  label: string;
}

export interface CreatePriceAlertInput {
  market: string;
  symbol: string;
  direction: AlertDirection;
  price: number;
  cooldownSec?: number;
}

/** 预警价格横线 overlay 分组（重建时按 groupId 精确清理，不误伤用户画线）。 */
export const PRICE_ALERT_OVERLAY_GROUP = "alert-price-lines";

export const ALERT_DIRECTION_OPTIONS: readonly { value: AlertDirection; label: string }[] = [
  { value: "above", label: "价格高于" },
  { value: "below", label: "价格低于" },
];

function asRecord(v: unknown): Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v) ? (v as Record<string, unknown>) : {};
}

function parseCondition(raw: unknown): Record<string, unknown> {
  if (typeof raw === "string") {
    try {
      return asRecord(JSON.parse(raw));
    } catch {
      return {};
    }
  }
  return asRecord(raw);
}

function toPositiveNumber(v: unknown): number | undefined {
  if (typeof v === "number") return Number.isFinite(v) && v > 0 ? v : undefined;
  if (typeof v === "string" && v.trim()) {
    const n = Number(v);
    return Number.isFinite(n) && n > 0 ? n : undefined;
  }
  return undefined;
}

/** 规则 symbol 归一化：兼容裸代码与 `MARKET:CODE` 两种写法。 */
export function normalizeRuleSymbol(raw: unknown, market: string): string {
  if (typeof raw !== "string") return "";
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const sep = trimmed.indexOf(":");
  if (sep <= 0) return trimmed;
  const prefix = trimmed.slice(0, sep);
  const code = trimmed.slice(sep + 1).trim();
  if (!code) return "";
  return prefix === market ? code : trimmed;
}

/** 价格展示：最多 6 位小数并去掉尾随 0（12.5 -> "12.5"，12 -> "12"）。 */
export function formatAlertPrice(price: number): string {
  if (!Number.isFinite(price)) return "-";
  return String(Number(price.toFixed(6)));
}

function directionLabel(direction: PriceAlertLineDirection): string {
  switch (direction) {
    case "above":
      return "高于";
    case "below":
      return "低于";
    case "range_low":
      return "区间下限";
    case "range_high":
      return "区间上限";
  }
}

function makeLine(
  rule: AlertRule,
  index: number,
  price: number,
  direction: PriceAlertLineDirection,
  ruleType: string,
): PriceAlertLine {
  const ruleId = rule.id || `${ruleType}-${index}`;
  return {
    id: `${ruleId}:${direction}`,
    ruleId,
    price,
    direction,
    ruleType,
    label: `${directionLabel(direction)} ${formatAlertPrice(price)}`,
  };
}

/**
 * 从规则列表中提取「当前用户在当前标的上的活跃价格类预警」：
 * - 仅 status=1（启用）
 * - 仅当前 market + symbol（兼容带/不带市场前缀）
 * - 仅 PRICE_ABOVE / PRICE_BELOW / PRICE_RANGE（含 condition JSON 的 threshold/low/high）
 */
export function extractPriceAlertLines(
  rules: readonly AlertRule[] | null | undefined,
  market: string,
  symbol: string,
): PriceAlertLine[] {
  if (!Array.isArray(rules)) return [];
  const target = symbol.trim();
  if (!target) return [];

  const out: PriceAlertLine[] = [];
  rules.forEach((rule, index) => {
    if (!rule || Number(rule.status) !== 1) return;
    if (rule.market && rule.market !== market) return;
    if (normalizeRuleSymbol(rule.symbol, market) !== target) return;

    const cond = parseCondition(rule.condition);
    const ruleType = String(rule.ruleType || "").toUpperCase();
    if (ruleType === "PRICE_ABOVE") {
      const price = toPositiveNumber(cond.threshold);
      if (price !== undefined) out.push(makeLine(rule, index, price, "above", ruleType));
      return;
    }
    if (ruleType === "PRICE_BELOW") {
      const price = toPositiveNumber(cond.threshold);
      if (price !== undefined) out.push(makeLine(rule, index, price, "below", ruleType));
      return;
    }
    if (ruleType === "PRICE_RANGE") {
      const low = toPositiveNumber(cond.low);
      const high = toPositiveNumber(cond.high);
      if (low !== undefined) out.push(makeLine(rule, index, low, "range_low", ruleType));
      if (high !== undefined) out.push(makeLine(rule, index, high, "range_high", ruleType));
    }
  });
  return out;
}

/** 构造快捷预警规则入参（与既有 AlertRule 契约一致，直接供 api.createRule 提交）。 */
export function buildPriceAlertRule(input: CreatePriceAlertInput): AlertRule {
  const ruleType = input.direction === "above" ? "PRICE_ABOVE" : "PRICE_BELOW";
  return {
    market: input.market,
    symbol: input.symbol.trim(),
    ruleType,
    condition: JSON.stringify({ threshold: input.price }),
    cooldownSec: input.cooldownSec ?? 60,
    status: 1,
  };
}

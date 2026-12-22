import { ApiError } from "@hq/api-client";
import type { CreateRadarInput, ScreenFilters, StrategyRadar, WebhookEndpointInput } from "@hq/shared";

export interface ImBindingFormValues {
  feishu?: string;
  dingtalk?: string;
  channelDefault?: string;
}

export interface WebhookBindingPayload {
  feishu?: string;
  dingtalk?: string;
  channelDefault?: string;
}

const MASK_MARKER = "***";

/** 服务端回显的脱敏掩码串（URL query 值或 `|secret` 段含 `***`），不得原样回传后端。 */
export function isMaskedWebhookValue(value: string | null | undefined): boolean {
  return typeof value === "string" && value.includes(MASK_MARKER);
}

/**
 * 判断单个绑定字段是否构成“实际改动”：掩码回显（含 `***`）与原始值相同均不算改动。
 * 显式清空（原值非空、当前为空串）与原值不同，算改动。
 */
export function isWebhookBindingFieldDirty(
  field: keyof ImBindingFormValues,
  value: string | null | undefined,
  originalValues?: ImBindingFormValues,
): boolean {
  const current = value ?? "";
  if (isMaskedWebhookValue(current)) return false;
  if (originalValues) return current !== (originalValues[field] ?? "");
  return true;
}

/**
 * 仅提交用户显式改动过、且非服务端掩码回显的绑定字段：
 * - 未修改/掩码回显字段为 undefined（JSON 序列化时省略，不覆盖后端）；
 * - 改动后为空（含 Select 清空）传空串 ""，表示显式清空绑定。
 */
export function buildWebhookBindingPayload(
  values: ImBindingFormValues,
  dirtyFields: ReadonlySet<string>,
  originalValues?: ImBindingFormValues,
): WebhookBindingPayload {
  const pick = (field: keyof ImBindingFormValues): string | undefined => {
    if (!dirtyFields.has(field)) return undefined;
    if (!isWebhookBindingFieldDirty(field, values[field], originalValues)) return undefined;
    return values[field] ?? "";
  };
  return {
    feishu: pick("feishu"),
    dingtalk: pick("dingtalk"),
    channelDefault: pick("channelDefault"),
  };
}

/** 校验开发者 Webhook 回调地址：非空必须以 https:// 开头；webhook 模式下必填。 */
export function validateHttpsHookUrl(value: string | undefined, pushMode?: string): string | null {
  const v = (value ?? "").trim();
  if (!v) {
    return pushMode === "webhook" ? "Webhook 模式必须填写 https:// 回调地址" : null;
  }
  if (!v.startsWith("https://")) return "回调地址必须以 https:// 开头";
  return null;
}

/** 开放平台凭据未开通判定：仅 40401 视为未开通，其余（5xx/网络/鉴权）必须展示真实错误重试态。 */
export function isDeveloperConfigNotActivated(error: unknown): boolean {
  return error instanceof ApiError && error.code === 40401;
}

/** 默认告警通道选项：仅套餐 allowSms===true 时补充短信选项。 */
export function buildChannelDefaultOptions(allowSms?: boolean): Array<{ value: string; label: string }> {
  const options = [
    { value: "feishu", label: "飞书机器人" },
    { value: "dd", label: "钉钉机器人" },
    { value: "email", label: "邮件" },
  ];
  if (allowSms === true) options.push({ value: "sms", label: "短信" });
  return options;
}

/** 规范编辑端点提交体：勾选清除密钥时透传 clearSecret:true，未填写新密钥则不传空 secret。 */
export function buildEndpointUpdatePayload(input: WebhookEndpointInput): WebhookEndpointInput {
  const secret = input.secret?.trim() ? input.secret : undefined;
  if (input.clearSecret === true) {
    return { ...input, clearSecret: true, secret };
  }
  const { clearSecret: _cleared, ...rest } = input;
  return { ...rest, secret };
}

/** 解析雷达绑定的多端点 ID 列表（JSON 数组字符串）。 */
export function parseEndpointIdsJson(endpointIdsJson?: string | null): string[] {
  if (!endpointIdsJson) return [];
  try {
    const raw: unknown = JSON.parse(endpointIdsJson);
    if (!Array.isArray(raw)) return [];
    return raw.filter((id): id is string => typeof id === "string" && id.trim().length > 0);
  } catch {
    return [];
  }
}

export interface RadarLogSymbol {
  symbol: string;
  name?: string;
  pct?: number;
  last?: number;
}

/** 解析 RadarTriggerLog.symbolsJson 为可展示的命中标的列表，兼容字符串数组/对象数组/脏数据。 */
export function parseRadarSymbols(symbolsJson?: string | null): RadarLogSymbol[] {
  if (!symbolsJson) return [];
  let raw: unknown;
  try {
    raw = JSON.parse(symbolsJson);
  } catch {
    return [];
  }
  if (!Array.isArray(raw)) return [];
  const out: RadarLogSymbol[] = [];
  for (const item of raw) {
    if (typeof item === "string") {
      const symbol = item.trim();
      if (symbol) out.push({ symbol });
      continue;
    }
    if (typeof item !== "object" || item === null) continue;
    const o = item as Record<string, unknown>;
    const symbol = typeof o.symbol === "string" ? o.symbol : typeof o.code === "string" ? o.code : "";
    if (!symbol.trim()) continue;
    out.push({
      symbol: symbol.trim(),
      ...(typeof o.name === "string" && o.name ? { name: o.name } : {}),
      ...(typeof o.pct === "number" ? { pct: o.pct } : {}),
      ...(typeof o.last === "number" ? { last: o.last } : {}),
    });
  }
  return out;
}

export interface RadarEditFormValues {
  name: string;
  market: string;
  intervalSec?: number;
  channelPrefer?: string;
  endpointIds?: string[];
  tradingHoursOnly?: boolean;
  cooldownSec?: number;
}

/** 雷达编辑表单 + 既有雷达 → PUT /api/v1/radars/{id} 入参（保留未在表单编辑的条件/过滤/排序）。 */
export function buildRadarUpdateInput(radar: StrategyRadar, values: RadarEditFormValues): CreateRadarInput {
  let condition: Record<string, unknown> = {};
  try {
    const parsed: unknown = JSON.parse(radar.conditionJson);
    if (typeof parsed === "object" && parsed !== null && !Array.isArray(parsed)) {
      condition = parsed as Record<string, unknown>;
    }
  } catch {
    condition = {};
  }
  let filters: ScreenFilters | undefined;
  if (radar.filtersJson) {
    try {
      const parsed: unknown = JSON.parse(radar.filtersJson);
      if (typeof parsed === "object" && parsed !== null && !Array.isArray(parsed)) {
        const obj = parsed as ScreenFilters;
        if (Object.keys(obj).length > 0) filters = obj;
      }
    } catch {
      filters = undefined;
    }
  }
  const endpointIds = (values.endpointIds ?? []).map((id) => id.trim()).filter(Boolean);
  return {
    name: values.name.trim(),
    market: values.market,
    condition,
    ...(filters ? { filters } : {}),
    sortBy: radar.sortBy,
    intervalSec: values.intervalSec ?? radar.intervalSec,
    channelPrefer: values.channelPrefer ?? radar.channelPrefer,
    endpointIds,
    tradingHoursOnly: values.tradingHoursOnly ?? radar.tradingHoursOnly === 1,
    cooldownSec: values.cooldownSec ?? radar.cooldownSec,
  };
}

import { ApiError } from "@hq/api-client";
import type { CreateRadarInput, ScreenFilters, StrategyRadar, WebhookEndpoint, WebhookEndpointInput } from "@hq/shared";

export { buildHookTemplatePreview, HOOK_TEMPLATE_VARS_HELP, type HookTemplatePreviewModel } from "./template-preview";

/** 校验开发者 Webhook 回调地址：非空必须以 https:// 开头；webhook 模式下必填。 */
export function validateHttpsHookUrl(value: string | undefined, pushMode?: string): string | null {
  const v = (value ?? "").trim();
  if (!v) {
    return pushMode === "webhook" ? "Webhook 模式必须填写 https:// 回调地址" : null;
  }
  if (!v.startsWith("https://")) return "回调地址必须以 https:// 开头";
  return null;
}

/** 开放平台凭据未开通判定：仅 40401 视为未开通，其余（5xx/网络/鉴权）展示错误重试态。 */
export function isDeveloperConfigNotActivated(error: unknown): boolean {
  return error instanceof ApiError && error.code === 40401;
}

/** 规范编辑端点提交体：勾选清除密钥时透传清除标记，未填写新密钥则省略空串。 */
export function buildEndpointUpdatePayload(input: WebhookEndpointInput): WebhookEndpointInput {
  const secret = input.secret?.trim() ? input.secret : undefined;
  if (input.clearSecret === true) {
    return { ...input, clearSecret: true, secret };
  }
  const { clearSecret: _cleared, ...rest } = input;
  return { ...rest, secret };
}

export const QUIET_HOURS_DEFAULT_TZ = "Asia/Shanghai";
export const QUIET_HOURS_DEFAULT_START = "22:00";
export const QUIET_HOURS_DEFAULT_END = "08:00";

const QUIET_HOURS_CLOCK_RE = /^([01]\d|2[0-3]):[0-5]\d$/;

export const QUIET_HOURS_TZ_OPTIONS = [
  { value: "Asia/Shanghai", label: "Asia/Shanghai（UTC+8）" },
  { value: "Asia/Hong_Kong", label: "Asia/Hong_Kong（UTC+8）" },
  { value: "Asia/Tokyo", label: "Asia/Tokyo（UTC+9）" },
  { value: "Europe/London", label: "Europe/London" },
  { value: "America/New_York", label: "America/New_York" },
  { value: "UTC", label: "UTC" },
];

export const BATCH_WINDOW_OPTIONS = [
  { value: 0, label: "0s（即时推送）" },
  { value: 10, label: "10s 聚合" },
  { value: 30, label: "30s 聚合" },
  { value: 60, label: "60s 聚合" },
];

export interface QuietHoursConfig {
  enabled: boolean;
  start: string;
  end: string;
  tz: string;
}

/** 解析静默时段 JSON：固定 {"start","end","tz"}，null/空串/非法 JSON 保守视为关闭。 */
export function parseQuietHoursJson(raw?: string | null): QuietHoursConfig {
  const defaults: QuietHoursConfig = {
    enabled: false,
    start: QUIET_HOURS_DEFAULT_START,
    end: QUIET_HOURS_DEFAULT_END,
    tz: QUIET_HOURS_DEFAULT_TZ,
  };
  const text = (raw ?? "").trim();
  if (!text || text.toLowerCase() === "null") return defaults;
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return defaults;
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) return defaults;
  const obj = parsed as Record<string, unknown>;
  const start = typeof obj.start === "string" ? obj.start.trim() : "";
  const end = typeof obj.end === "string" ? obj.end.trim() : "";
  if (!start || !end) return defaults;
  const tz = typeof obj.tz === "string" && obj.tz.trim() ? obj.tz.trim() : QUIET_HOURS_DEFAULT_TZ;
  return { enabled: true, start, end, tz };
}

/** 校验 HH:mm 时钟格式（支持跨午夜，如 22:00 至 08:00）。 */
export function validateQuietHoursClock(value?: string | null): string | null {
  const text = (value ?? "").trim();
  if (!text) return "请输入时间（HH:mm）";
  if (!QUIET_HOURS_CLOCK_RE.test(text)) return "时间格式需为 HH:mm（如 22:00）";
  return null;
}

export interface QuietHoursFormValues {
  quietHoursEnabled?: boolean;
  quietHoursStart?: string;
  quietHoursEnd?: string;
  quietHoursTz?: string;
}

/** 表单静默时段字段 → quietHoursJson；关闭时返回 null。 */
export function buildQuietHoursJson(values: QuietHoursFormValues): string | null {
  if (values.quietHoursEnabled !== true) return null;
  const start = (values.quietHoursStart ?? "").trim();
  const end = (values.quietHoursEnd ?? "").trim();
  const startErr = validateQuietHoursClock(start);
  if (startErr) throw new Error(`静默时段开始${startErr}`);
  const endErr = validateQuietHoursClock(end);
  if (endErr) throw new Error(`静默时段结束${endErr}`);
  const tz = (values.quietHoursTz ?? "").trim() || QUIET_HOURS_DEFAULT_TZ;
  return JSON.stringify({ start, end, tz });
}

/** 合法聚合窗口秒数归一：非法/负值归 0（即时），上限 3600。 */
export function normalizeBatchWindowSec(value?: number | null): number {
  if (typeof value !== "number" || !Number.isFinite(value) || value <= 0) return 0;
  return Math.min(3600, Math.floor(value));
}

export interface EndpointFormValues extends WebhookEndpointInput, QuietHoursFormValues {}

/** 编辑端点 → 表单初始值（回填静默时段与聚合窗口）。 */
export function buildEndpointFormValues(ep: WebhookEndpoint): EndpointFormValues {
  const quiet = parseQuietHoursJson(ep.quietHoursJson);
  return {
    name: ep.name,
    endpointType: ep.endpointType,
    url: ep.url,
    secret: "",
    clearSecret: false,
    templateBody: ep.templateBody,
    tradingHoursOnly: ep.tradingHoursOnly,
    enabled: ep.enabled,
    batchWindowSec: normalizeBatchWindowSec(ep.batchWindowSec),
    quietHoursEnabled: quiet.enabled,
    quietHoursStart: quiet.start,
    quietHoursEnd: quiet.end,
    quietHoursTz: quiet.tz,
  };
}

/** 表单值 → 端点创建/更新输入。 */
export function buildEndpointInputFromForm(values: EndpointFormValues): WebhookEndpointInput {
  const { quietHoursEnabled, quietHoursStart, quietHoursEnd, quietHoursTz, batchWindowSec, enabled, ...rest } = values;
  return {
    ...rest,
    ...(enabled === undefined ? {} : { enabled }),
    quietHoursJson: buildQuietHoursJson({ quietHoursEnabled, quietHoursStart, quietHoursEnd, quietHoursTz }),
    batchWindowSec: normalizeBatchWindowSec(batchWindowSec),
  };
}

export interface EndpointHealthSummary {
  status: "healthy" | "degraded";
  color: "green" | "red";
  label: string;
  failures: number;
  failuresLabel: string;
  lastErrorAt?: string | null;
}

/** 端点健康度视图模型：健康绿色、降级红色，附带连续失败次数。 */
export function summarizeEndpointHealth(
  ep: Pick<WebhookEndpoint, "healthStatus" | "consecutiveFailures" | "lastErrorAt">,
): EndpointHealthSummary {
  const degraded = ep.healthStatus === "degraded";
  const failures =
    typeof ep.consecutiveFailures === "number" && Number.isFinite(ep.consecutiveFailures) && ep.consecutiveFailures > 0
      ? Math.floor(ep.consecutiveFailures)
      : 0;
  return {
    status: degraded ? "degraded" : "healthy",
    color: degraded ? "red" : "green",
    label: degraded ? "降级" : "健康",
    failures,
    failuresLabel: failures > 0 ? `连续失败 ${failures} 次` : "无连续失败",
    lastErrorAt: ep.lastErrorAt ?? null,
  };
}

/** 解析策略雷达绑定的多端点 ID 数组 JSON。 */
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

/** 雷达触发日志命中标的规范结构（与后端 RadarDispatcher 写入契约一致）。 */
export interface RadarSymbolItem {
  symbol: string;
  name?: string;
  pct?: number;
  last?: number;
}

/** 严格解析 RadarTriggerLog.symbolsJson 为 RadarSymbolItem[]，忽略非对象或缺少 symbol 的异常项。 */
export function parseRadarSymbols(symbolsJson?: string | null): RadarSymbolItem[] {
  if (!symbolsJson) return [];
  let raw: unknown;
  try {
    raw = JSON.parse(symbolsJson);
  } catch {
    return [];
  }
  if (!Array.isArray(raw)) return [];
  const out: RadarSymbolItem[] = [];
  for (const item of raw) {
    if (typeof item !== "object" || item === null || Array.isArray(item)) continue;
    const o = item as Record<string, unknown>;
    if (typeof o.symbol !== "string" || !o.symbol.trim()) continue;
    out.push({
      symbol: o.symbol.trim(),
      ...(typeof o.name === "string" && o.name.trim() ? { name: o.name.trim() } : {}),
      ...(typeof o.pct === "number" && Number.isFinite(o.pct) ? { pct: o.pct } : {}),
      ...(typeof o.last === "number" && Number.isFinite(o.last) ? { last: o.last } : {}),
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

/** 雷达编辑表单 + 既有雷达 → 更新请求体（保留原有条件、过滤器与排序）。 */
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

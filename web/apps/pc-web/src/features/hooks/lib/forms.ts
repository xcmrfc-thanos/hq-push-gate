import { ApiError } from "@hq/api-client";
import {
  type CreateRadarInput,
  HOOK_TEMPLATE_SAMPLE,
  renderHookTemplatePreview,
  type ScreenFilters,
  type StrategyRadar,
  type WebhookEndpointInput,
  type WebhookEndpointType,
  type WebhookEndpointView,
} from "@hq/shared";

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

/** 静默时段默认时区（与冻结契约一致）。 */
export const QUIET_HOURS_DEFAULT_TZ = "Asia/Shanghai";

/** 静默时段默认开始/结束时间（跨午夜示例）。 */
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

/** 解析冻结契约 quiet_hours_json：固定 {"start","end","tz"}，null/空串=关闭，畸形 JSON 保守视为关闭。 */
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

/** 校验 HH:mm 时钟格式（与后端 WebhookEndpointService 校验一致，支持跨午夜）。 */
export function validateQuietHoursClock(value?: string | null): string | null {
  const text = (value ?? "").trim();
  if (!text) return "请输入时间（HH:mm）";
  if (!QUIET_HOURS_CLOCK_RE.test(text)) return "时间格式需为 HH:mm（如 22:00）";
  return null;
}

/** 表单静默时段字段 → 冻结契约 quiet_hours_json；关闭/未启用返回 null。 */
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

/** 合法聚合窗口秒数归一：非法/负值归 0（即时），上限 3600 与后端校验保持一致。 */
export function normalizeBatchWindowSec(value?: number | null): number {
  if (typeof value !== "number" || !Number.isFinite(value) || value <= 0) return 0;
  return Math.min(3600, Math.floor(value));
}

export interface QuietHoursFormValues {
  quietHoursEnabled?: boolean;
  quietHoursStart?: string;
  quietHoursEnd?: string;
  quietHoursTz?: string;
}

export interface EndpointFormValues extends WebhookEndpointInput, QuietHoursFormValues {}

/** 编辑端点 → 表单初始值（回填静默时段 JSON 与聚合窗口）。 */
export function buildEndpointFormValues(ep: WebhookEndpointView): EndpointFormValues {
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

/** 表单值 → 端点创建/更新输入（包含 quietHoursJson / batchWindowSec 冻结字段）。 */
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

/** 端点健康度视图模型：healthy 绿 / degraded 红，附带连续失败次数。 */
export function summarizeEndpointHealth(
  ep: Pick<WebhookEndpointView, "healthStatus" | "consecutiveFailures" | "lastErrorAt">,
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

export interface HookTemplatePreviewModel {
  kind: "json" | "feishu-card" | "markdown";
  title: string;
  content: string;
  rendered: string;
  jsonValid: boolean;
  isDefault: boolean;
  sample: Record<string, unknown>;
}

function defaultTemplateForType(endpointType: WebhookEndpointType): string {
  switch (endpointType) {
    case "feishu":
      return "【{{name}}（{{symbol}}）】现价 {{price}}，涨幅 {{pct}}%（{{hit_reason}}）";
    case "dd":
      return "### {{name}}（{{symbol}}）\n- 现价：{{price}}\n- 涨幅：{{pct}}%\n- 原因：{{hit_reason}}";
    case "wecom":
      return "**{{name}}（{{symbol}}）** 现价 **{{price}}**，涨幅 **{{pct}}%**（{{hit_reason}}）";
    default:
      return JSON.stringify(HOOK_TEMPLATE_SAMPLE, null, 2);
  }
}

/**
 * 端点模板实时预览（纯内存，使用内置模拟行情）：
 * - webhook：渲染最终 JSON（合法 JSON 自动美化，非法 JSON 仍展示原文并标记)；
 * - feishu：组装飞书交互卡片 JSON；
 * - dd / wecom：展示钉钉 / 企微 Markdown 渲染结果。
 */
export function buildHookTemplatePreview(
  endpointType: WebhookEndpointType,
  templateBody?: string | null,
): HookTemplatePreviewModel {
  const sample: Record<string, unknown> = { ...HOOK_TEMPLATE_SAMPLE };
  const rawTemplate = (templateBody ?? "").trim();
  const isDefault = rawTemplate.length === 0;
  const template = isDefault ? defaultTemplateForType(endpointType) : rawTemplate;
  const rendered = renderHookTemplatePreview(template, sample);

  if (endpointType === "webhook") {
    let content = rendered;
    let jsonValid = false;
    try {
      const parsed: unknown = JSON.parse(rendered);
      content = JSON.stringify(parsed, null, 2);
      jsonValid = true;
    } catch {
      content = rendered;
      jsonValid = false;
    }
    return {
      kind: "json",
      title: isDefault ? "最终 Webhook JSON（默认模板）" : "最终 Webhook JSON",
      content,
      rendered,
      jsonValid,
      isDefault,
      sample,
    };
  }

  if (endpointType === "feishu") {
    const card = {
      msg_type: "interactive",
      card: {
        header: {
          title: { tag: "plain_text", content: `${String(sample.name)}（${String(sample.symbol)}）` },
        },
        elements: [{ tag: "markdown", content: rendered }],
      },
    };
    return {
      kind: "feishu-card",
      title: isDefault ? "飞书卡片预览（默认模板）" : "飞书卡片预览",
      content: JSON.stringify(card, null, 2),
      rendered,
      jsonValid: true,
      isDefault,
      sample,
    };
  }

  return {
    kind: "markdown",
    title: `${endpointType === "dd" ? "钉钉" : "企业微信"} Markdown 预览${isDefault ? "（默认模板）" : ""}`,
    content: rendered,
    rendered,
    jsonValid: false,
    isDefault,
    sample,
  };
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

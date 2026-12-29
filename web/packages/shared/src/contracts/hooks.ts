// 策略雷达、多端点 Webhook 与开发者开放平台契约。
import type { AIScreenSymbol, ScreenFilters } from "./ai";

export interface StrategyRadar {
  id: string;
  userId: string;
  name: string;
  market: string;
  conditionJson: string;
  filtersJson?: string | null;
  sortBy: string;
  intervalSec: number;
  channelPrefer: string;
  endpointIdsJson?: string | null;
  tradingHoursOnly?: number;
  cooldownSec: number;
  status: number;
  lastRunAt?: string | null;
  lastHitCount: number;
  lastHitsJson?: string | null;
  createdAt?: string;
}

export interface CreateRadarInput {
  name: string;
  market: string;
  condition: Record<string, unknown>;
  filters?: ScreenFilters;
  sortBy?: string;
  intervalSec?: number;
  channelPrefer?: string;
  endpointIds?: string[];
  tradingHoursOnly?: boolean;
  cooldownSec?: number;
}

export interface RadarTriggerLog {
  id: string;
  radarId: string;
  userId: string;
  eventType: string;
  symbolsJson: string;
  hitCount: number;
  channel: string;
  endpointId?: string | null;
  endpointName?: string | null;
  delivered: number;
  statusCode?: number | null;
  latencyMs?: number | null;
  errorMsg?: string | null;
  triggeredAt: string;
}

export type WebhookEndpointType = "webhook" | "feishu" | "dd" | "wecom";
export type WebhookEndpointHealth = "healthy" | "degraded";

export interface WebhookEndpoint {
  id: string;
  name: string;
  endpointType: WebhookEndpointType;
  url: string;
  secretMasked: string;
  templateBody: string;
  tradingHoursOnly: boolean;
  enabled: boolean;
  /** 推送治理字段：静默时段 JSON（null/空串=关闭）、批量合并窗口秒数（0=关闭） */
  quietHoursJson?: string | null;
  batchWindowSec?: number;
  /** 端点健康度：连续失败达到阈值降级 degraded，成功后恢复 healthy */
  healthStatus?: WebhookEndpointHealth;
  consecutiveFailures?: number;
  lastErrorAt?: string | null;
  createdAt?: string;
}

/** 过渡兼容别名：WebhookEndpointView 与 WebhookEndpoint 同构。 */
export type WebhookEndpointView = WebhookEndpoint;

export interface WebhookEndpointInput {
  name: string;
  endpointType: WebhookEndpointType;
  url: string;
  secret?: string;
  /** 显式清除已保存密钥（编辑端点时不再提交新 secret） */
  clearSecret?: boolean;
  templateBody?: string;
  tradingHoursOnly?: boolean;
  enabled?: boolean;
  quietHoursJson?: string | null;
  batchWindowSec?: number;
}

/** 端点模板实时预览（POST /api/v1/hooks/endpoints/preview-template） */
export interface WebhookTemplatePreviewInput {
  endpointType: WebhookEndpointType;
  templateBody: string;
}

export interface WebhookTemplatePreviewResp {
  rendered: string;
  sample: Record<string, unknown>;
}

export interface RadarRunOutcome {
  hitCount: number;
  enteredCount: number;
  exitedCount: number;
  pushed: boolean;
  delivered: boolean;
  statusCode?: number | null;
  latencyMs?: number | null;
  errorMsg?: string | null;
  enteredSymbols: AIScreenSymbol[];
}

export interface DeveloperConfigView {
  access_key: string;
  app_secret: string;
  push_mode: "ws" | "webhook";
  hook_url: string;
}

export interface HookTestResp {
  delivered: boolean;
  status_code?: number;
  latency_ms?: number;
}

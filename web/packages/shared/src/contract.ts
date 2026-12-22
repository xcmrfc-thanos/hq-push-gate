// REST / WS 契约类型（docs/04 §6/§7，冻结项）。
import { joinSymbol } from "./market";

/** 统一响应信封（docs/04 §6：{code,msg,data}） */
export interface ApiEnvelope<T> {
  code: number;
  msg: string;
  data?: T;
}

/** 行情快照条目（REST /quote/snapshot 返回 Redis hash 字段；symbol 由服务端回填，缺失标的不返回） */
export interface QuoteSnapshot {
  symbol?: string;
  last: string | number;
  pct: string | number;
  vol: string | number;
  amount?: string | number;
  pre_close?: string | number;
  ts: string | number;
}

/** 标的搜索结果（GET /api/v1/quote/search） */
export interface QuoteSearchItem {
  market?: string;
  symbol: string;
  code?: string;
  name?: string;
}

/** WS 推送条目（docs/04 §7：{symbol,last,pct,vol,ts}） */
export interface QuotePush {
  symbol: string; // "A_SHARE:600000"
  last: number;
  pct: number;
  vol: number;
  ts: number;
}

/** 历史K线条目（REST /quote/kline 返回，docs/04 §6） */
export interface KlineBar {
  t: number; // begin_ts 毫秒
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
  a?: number;
}

/** WS 告警条目（docs/04 §7：{deliveryId,eventId,ruleId,symbol,title,detail,ts}） */
export interface AlertPush {
  deliveryId: string;
  eventId: string;
  ruleId: string;
  symbol: string;
  title: string;
  detail: string;
  ts: number;
}

/** 补拉条目（GET /alerts：未 ACK 且未过期的投递，notify -> biz-service 代理） */
export interface AlertRecord {
  delivery_id: string;
  event_id: string;
  rule_id: string;
  market: string;
  symbol: string;
  title: string;
  trigger_at: string;
  cursor_id: number;
}

/** 预警规则（alert_rule） */
export interface AlertRule {
  id?: string;
  market: string;
  symbol: string;
  ruleType: string;
  condition: string; // JSON 字符串，如 {"threshold":12.5}
  cooldownSec: number;
  status: number;
  version?: number;
}

/** 冻结约定（docs/04 §7） */
export const WS_LIMITS = {
  MAX_SUBS_PER_CONN: 200,
  HEARTBEAT_SEC: 30,
  /** 重连指数退避：1s 起倍增，上限 60s（docs/04 §7-3） */
  RECONNECT_MIN_MS: 1000,
  RECONNECT_MAX_MS: 60000,
  /** 上行帧速率上限（超限服务端直接断连）；客户端 ACK 按其一半限速发送，给 sub/ping 留余量 */
  MAX_CLIENT_FRAMES_PER_SEC: 20,
  /** /quote/snapshot 单次最多标的数（biz-service 校验） */
  MAX_SNAPSHOT_SYMBOLS: 50,
} as const;

export function alertRecordToPush(r: AlertRecord): AlertPush {
  return {
    deliveryId: r.delivery_id,
    eventId: r.event_id,
    ruleId: r.rule_id,
    symbol: joinSymbol(r.market, r.symbol),
    title: r.title,
    detail: "",
    ts: Date.parse(r.trigger_at),
  };
}

/** 解析服务端回填的 symbol：兼容裸代码（600000）与已带市场前缀（A_SHARE:600000）。 */
function normalizeRowSymbol(market: string, raw: unknown): { code: string; key: string } | undefined {
  if (typeof raw !== "string") return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  const sep = trimmed.indexOf(":");
  if (sep <= 0) return { code: trimmed, key: joinSymbol(market, trimmed) };
  const prefix = trimmed.slice(0, sep);
  const code = trimmed.slice(sep + 1).trim();
  if (!code) return undefined;
  if (prefix === market) return { code, key: joinSymbol(market, code) };
  return { code, key: trimmed };
}

/**
 * 快照行 -> 推送条目。含 symbol 字段的行优先按 symbol 匹配（兼容裸代码与带市场前缀）；
 * 旧版服务端不回填 symbol 时，仅当返回条数与请求一致才按下标对齐
 * （缺失标的会被服务端跳过，条数不等时下标必然错位，宁可丢弃）；
 * 若下标位置已被其它行的显式 symbol 占用，则丢弃该无 symbol 行，避免重复错配。
 */
export function snapshotRowsToQuotes(market: string, requested: readonly string[], rows: QuoteSnapshot[]): QuotePush[] {
  const aligned = rows.length === requested.length;
  const explicit = rows.map((r) => normalizeRowSymbol(market, r.symbol));
  const explicitCodes = new Set<string>();
  for (const item of explicit) {
    if (item) explicitCodes.add(item.code);
  }

  const toPush = (r: QuoteSnapshot, symbol: string): QuotePush => ({
    symbol,
    last: Number(r.last),
    pct: Number(r.pct),
    vol: Number(r.vol),
    ts: Number(r.ts),
  });

  const out: QuotePush[] = [];
  rows.forEach((r, i) => {
    const matched = explicit[i];
    if (matched) {
      out.push(toPush(r, matched.key));
      return;
    }
    if (!aligned) return;
    const code = requested[i]?.trim();
    if (!code || explicitCodes.has(code)) return;
    out.push(toPush(r, joinSymbol(market, code)));
  });
  return out;
}

// ---- AI 选股（schema v2，ADR-042；meta 契约 = GET /api/v1/ai/meta，docs/04 §6） ----

export interface AIFieldMeta {
  name: string;
  label: string;
  type: "float" | "enum" | "bool";
  gt?: number;
  ge?: number;
  le?: number;
  /** ne/ale：非零/绝对值上限口径（PCT_CHANGE threshold: ne=0, ale=100） */
  ne?: number;
  ale?: number;
  values?: string[];
  required?: boolean;
}

export interface AITypeMeta {
  type: string;
  label: string;
  /** 订阅转换目标（VOLUME_ABOVE/VOLUME_BELOW/PCT_RANGE/AMOUNT_ABOVE → INDICATOR，空串=日频策略雷达专用） */
  rule_type: string;
  scope?: "realtime" | "daily";
  fields: AIFieldMeta[];
}

export interface AISortOption {
  value: string;
  label: string;
}

export interface ScreenFilters {
  exclude_st?: boolean;
  boards?: string[];
  industries?: string[];
  concepts?: string[];
  pe_min?: number;
  pe_max?: number;
  pb_max?: number;
  market_cap_min?: number;
  market_cap_max?: number;
  turnover_min?: number;
  vol_ratio_min?: number;
  main_inflow_min?: number;
  main_inflow_pct_min?: number;
  roe_min?: number;
}

export interface AIMeta {
  condition_version: number;
  groups: { max_depth: number; max_items: number; subscribable?: boolean };
  sort_options?: AISortOption[];
  filter_options?: {
    boards: Array<{ value: string; label: string }>;
  };
  query_types: AITypeMeta[];
}

export interface AIParseResp {
  condition: Record<string, unknown>;
  explain?: string | null;
  condition_version: number;
}

export interface AIScreenSymbol {
  symbol: string;
  name?: string;
  board?: string;
  market_board?: string;
  industry?: string;
  concepts?: string;
  last: number;
  pct: number;
  volume: number;
  amount?: number;
  /** 全量基本面与日频指标字段（选股表格动态列与模板排序消费） */
  pe_ttm?: number | null;
  pb?: number | null;
  market_cap?: number | null;
  turnover_rate?: number | null;
  volume_ratio?: number | null;
  main_net_inflow?: number | null;
  main_inflow_pct?: number | null;
  roe?: number | null;
  rsi14?: number | null;
  vol_ratio_5d?: number | null;
  consec_up_days?: number | null;
  amplitude?: number | null;
  hit_reason?: string;
}

export interface ScreenSummary {
  total: number;
  avg_pct: number;
  up_count: number;
  down_count: number;
  total_amount: number;
  top_gainer: { symbol: string; name: string; pct: number } | null;
  top_industries: Array<{ name: string; count: number }>;
  highlights: string[];
  disclaimer: string;
}

/** 多轮对话上一轮摘要的标的快照（后端口径白名单：symbol/name/industry/board/pct/last/amount） */
export interface AIChatPrevSymbol {
  symbol: string;
  name?: string;
  industry?: string;
  board?: string;
  pct?: number;
  last?: number;
  amount?: number;
}

/** 多轮对话上一轮摘要结构化对象（POST /api/v1/ai/chat prev_summary，字段与后端 sanitize_prev_summary 白名单一致） */
export interface AIChatPrevSummary {
  total?: number;
  avg_pct?: number;
  top_industries?: Array<{ name: string; count: number }>;
  symbols?: AIChatPrevSymbol[];
}

export interface AIQueryResp {
  condition: Record<string, unknown>;
  explain?: string | null;
  filters?: ScreenFilters;
  changes?: string;
  symbols: AIScreenSymbol[];
  summary?: ScreenSummary;
  prev_summary?: AIChatPrevSummary | string | null;
  sort_by?: string;
  market?: string;
  cached?: boolean;
  condition_version: number;
}

/** 近 N 天命中频次预览（POST /api/v1/ai/preview-frequency，冻结契约） */
export interface AIFrequencyPreviewInput {
  condition: Record<string, unknown>;
  filters?: ScreenFilters;
  market?: string;
  days?: number;
}

export interface AIFrequencyPoint {
  date: string;
  hits: number;
}

export interface AIFrequencyPreviewResp {
  days: number;
  avg_daily: number;
  max_daily: number;
  min_daily: number;
  recent: AIFrequencyPoint[];
  note?: string;
}

// ---- 策略雷达（动态选股池 Hook，docs/14 P2-3）与开发者 Webhook 配置 ----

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

export interface WebhookEndpointView {
  id: string;
  name: string;
  endpointType: WebhookEndpointType;
  url: string;
  secretMasked: string;
  templateBody: string;
  tradingHoursOnly: boolean;
  enabled: boolean;
  /** V6 推送治理字段：静默时段 JSON（null/空串=关闭）、批量合并窗口秒数（0=关闭） */
  quietHoursJson?: string | null;
  batchWindowSec?: number;
  /** 端点健康度：连续失败达到阈值降级 degraded，成功后恢复 healthy */
  healthStatus?: WebhookEndpointHealth;
  consecutiveFailures?: number;
  lastErrorAt?: string | null;
  createdAt?: string;
}

/** 兼容旧命名：WebhookEndpoint 与 WebhookEndpointView 同构。 */
export type WebhookEndpoint = WebhookEndpointView;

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

/** 规则 Dry-Run 试跑（POST /api/v1/rules/dry-run） */
export interface DryRunRuleInput {
  market: string;
  symbol: string;
  ruleType: string;
  condition: string | Record<string, unknown>;
}

export interface DryRunRuleResp {
  matched: boolean;
  currentPrice: number;
  currentPct: number;
  currentVolume: number;
  currentAmount: number;
  reason: string;
}

/** 规则批量启停（POST /api/v1/rules/batch-status） */
export interface BatchToggleRulesResp {
  updated: number;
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

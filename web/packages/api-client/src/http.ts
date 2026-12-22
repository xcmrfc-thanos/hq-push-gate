import type {
  AIChatPrevSummary,
  AIFrequencyPreviewInput,
  AIFrequencyPreviewResp,
  AIMeta,
  AIParseResp,
  AIQueryResp,
  AlertRecord,
  AlertRule,
  BatchToggleRulesResp,
  CreateRadarInput,
  DeveloperConfigView,
  DryRunRuleInput,
  DryRunRuleResp,
  HookTestResp,
  KlineBar,
  QuoteSearchItem,
  QuoteSnapshot,
  RadarRunOutcome,
  RadarTriggerLog,
  ScreenFilters,
  ScreenSummary,
  StrategyRadar,
  WebhookEndpointInput,
  WebhookEndpointType,
  WebhookEndpointView,
  WebhookTemplatePreviewInput,
  WebhookTemplatePreviewResp,
} from "@hq/shared";
import ky, { type KyInstance, type Options } from "ky";
import { ApiError, isUnauthorized, readEnvelope } from "./envelope";

/** 鉴权钩子：token 的唯一来源是调用方的会话 store（ApiClient 自身不持有 token）。 */
export interface AuthHandlers {
  getAccessToken(): string | null;
  getRefreshToken(): string | null;
  onTokensRefreshed(tokens: { accessToken: string; refreshToken?: string }): void;
  onUnauthorized(): void;
}

export interface ApiClientOptions {
  /** 空串 = 同源相对路径（dev 走 vite 代理，生产走 APISIX） */
  baseUrl?: string;
  auth?: AuthHandlers;
  /** JSON 请求默认超时（与 openmodel 一致取 10s） */
  timeoutMs?: number;
  fetch?: typeof fetch;
}

export interface RequestOptions {
  signal?: AbortSignal;
}

export interface AuthSession {
  user_id: string;
  access_token: string;
  refresh_token: string;
}

/** POST /api/v1/auth/logout 响应 */
export interface LogoutResp {
  logged_out: boolean;
}

/** GET /api/v1/me/export 响应（个人数据导出，结构随服务端演进） */
export type MyDataExport = Record<string, unknown>;

/** DELETE /api/v1/me/account 响应 */
export interface DeleteAccountResp {
  deleted: boolean;
  deleted_rows?: Record<string, number>;
}

/** GET /api/v1/me/plan 回显（保留 UserVip 全字段；webhook 已由服务端脱敏） */
export interface PlanView {
  userId?: string;
  planType?: string;
  expireTime?: number | string | null;
  h5MaxSub?: number;
  apiMaxSub?: number;
  allowSms?: boolean;
  channelDefault?: string;
  dingtalkWebhook?: string | null;
  feishuWebhook?: string | null;
}

type Method = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

interface CallOptions extends RequestOptions {
  body?: unknown;
  timeoutMs?: number;
  /** 登录/注册等匿名接口：不带 Authorization、不触发换发 */
  anonymous?: boolean;
}

const REFRESH_PATH = "/api/v1/auth/refresh";

/**
 * REST 客户端（docs/04 §6）：统一信封解析、Bearer 注入、401 单飞换发后重放一次。
 * 重试交给 TanStack Query（ky retry=0），避免两层重试叠加。
 */
export class ApiClient {
  private readonly http: KyInstance;
  private readonly baseUrl: string;
  private readonly auth?: AuthHandlers;
  private refreshing: Promise<boolean> | null = null;

  constructor(options: ApiClientOptions = {}) {
    this.baseUrl = (options.baseUrl ?? "").replace(/\/$/, "");
    this.auth = options.auth;
    this.http = ky.create({
      timeout: options.timeoutMs ?? 10_000,
      retry: 0,
      throwHttpErrors: false,
      ...(options.fetch ? { fetch: options.fetch } : {}),
    });
  }

  private async call<T>(method: Method, path: string, opts: CallOptions = {}, retried = false): Promise<T> {
    const token = opts.anonymous ? null : (this.auth?.getAccessToken() ?? null);
    const init: Options = { method };
    if (opts.body !== undefined) init.json = opts.body;
    if (opts.timeoutMs !== undefined) init.timeout = opts.timeoutMs;
    if (opts.signal) init.signal = opts.signal;
    if (token) init.headers = { Authorization: `Bearer ${token}` };

    const resp = await this.http(this.baseUrl + path, init);
    const env = await readEnvelope<T>(resp);
    if (isUnauthorized(resp.status, env.code) && this.auth && !opts.anonymous && !retried) {
      if (await this.renew(token)) return this.call<T>(method, path, opts, true);
      this.auth.onUnauthorized();
    }
    if (env.code !== 0) throw new ApiError(resp.status, env.code, env.msg || `api error code=${env.code}`);
    return env.data as T;
  }

  /** 单飞换发：并发 401 只打一次 /auth/refresh；若 token 已被其它请求换新则直接重放。 */
  private renew(staleToken: string | null): Promise<boolean> {
    const current = this.auth?.getAccessToken() ?? null;
    if (current && current !== staleToken) return Promise.resolve(true);
    if (!this.refreshing) {
      this.refreshing = this.refresh().finally(() => {
        this.refreshing = null;
      });
    }
    return this.refreshing;
  }

  /** 一次性 WS 票据（POST /api/v1/auth/ws-ticket，w2-data-pipe 提供）：避免长效 JWT 进 WS URL Query。 */
  wsTicket() {
    return this.call<{ ticket: string; expires_in: number }>("POST", "/api/v1/auth/ws-ticket");
  }

  /** 用户套餐与默认通道/脱敏绑定回显（GET /api/v1/me/plan）。 */
  getPlan(opts?: RequestOptions) {
    return this.call<PlanView>("GET", "/api/v1/me/plan", opts);
  }

  /** 直接走 ky（不经 call），refresh 自身 401 不会递归换发。 */
  private async refresh(): Promise<boolean> {
    const refreshToken = this.auth?.getRefreshToken();
    if (!refreshToken) return false;
    try {
      const resp = await this.http(this.baseUrl + REFRESH_PATH, {
        method: "POST",
        json: { refresh_token: refreshToken },
      });
      const env = await readEnvelope<{ access_token?: string; refresh_token?: string }>(resp);
      const access = env.data?.access_token;
      if (env.code !== 0 || !access) return false;
      this.auth?.onTokensRefreshed({ accessToken: access, refreshToken: env.data?.refresh_token });
      return true;
    } catch {
      return false;
    }
  }

  // ---- auth ----
  register(username: string, password: string, captchaToken?: string) {
    return this.call<AuthSession>("POST", "/api/v1/auth/register", {
      body: { username, password, ...(captchaToken ? { captcha_token: captchaToken } : {}) },
      anonymous: true,
    });
  }

  login(username: string, password: string, captchaToken?: string) {
    return this.call<AuthSession>("POST", "/api/v1/auth/login", {
      body: { username, password, ...(captchaToken ? { captcha_token: captchaToken } : {}) },
      anonymous: true,
    });
  }

  /** 登出：带当前 Bearer + refreshToken，服务端吊销 access jti 黑名单与 refresh 白名单。 */
  logout() {
    const refreshToken = this.auth?.getRefreshToken();
    return this.call<LogoutResp>("POST", "/api/v1/auth/logout", {
      body: { ...(refreshToken ? { refresh_token: refreshToken } : {}) },
    });
  }

  // ---- 个人中心 / 隐私（GET /api/v1/me/*） ----
  bindEmail(email: string) {
    return this.call<void>("PUT", "/api/v1/me/bindings/email", { body: { email } });
  }

  bindPhone(phone: string) {
    return this.call<void>("PUT", "/api/v1/me/bindings/phone", { body: { phone } });
  }

  exportMyData(opts?: RequestOptions) {
    return this.call<MyDataExport>("GET", "/api/v1/me/export", opts);
  }

  deleteAccount(password: string) {
    return this.call<DeleteAccountResp>("DELETE", "/api/v1/me/account", { body: { password } });
  }

  // ---- quote ----
  snapshot(market: string, symbols: readonly string[], opts?: RequestOptions) {
    const q = new URLSearchParams({ market, symbols: symbols.join(",") });
    return this.call<QuoteSnapshot[]>("GET", `/api/v1/quote/snapshot?${q}`, opts);
  }

  /** 标的搜索（GET /api/v1/quote/search?keyword=，按代码/名称模糊匹配，可选市场过滤）。 */
  searchQuotes(q: string, market?: string, opts?: RequestOptions) {
    const params = new URLSearchParams({ keyword: q });
    if (market) params.set("market", market);
    return this.call<QuoteSearchItem[]>("GET", `/api/v1/quote/search?${params}`, opts);
  }

  /** 历史K线（docs/04 §6）：period 1/5 基期，15/30/60/1440 服务端由 1m 滚动。 */
  kline(market: string, symbol: string, period: number, limit = 500, opts?: RequestOptions) {
    const q = new URLSearchParams({ market, symbol, period: String(period), limit: String(limit) });
    return this.call<KlineBar[]>("GET", `/api/v1/quote/kline?${q}`, opts);
  }

  // ---- ai 选股（docs/04 §6：/api/v1/ai/*，schema v2 ADR-042 + docs/14 P1） ----
  /** 仅自然语言 → 条件解析（跳过 CK 查询，避免编排器双次查库） */
  aiParse(q: string) {
    return this.call<AIParseResp>("POST", "/api/v1/ai/parse", { body: { q }, timeoutMs: 30_000 });
  }

  /** NL2Condition + 执行筛选，超时放宽到 30s */
  aiQuery(q: string, limit = 50, opts?: { market?: string; sortBy?: string }) {
    return this.call<AIQueryResp>("POST", "/api/v1/ai/query", {
      body: {
        q,
        limit,
        ...(opts?.market ? { market: opts.market } : {}),
        ...(opts?.sortBy ? { sort_by: opts.sortBy } : {}),
      },
      timeoutMs: 30_000,
    });
  }

  /** 多轮对话式选股（docs/14 P2-2）：携带上一轮条件/过滤/排序/摘要增量编译并输出客观盘面总结 */
  aiChat(req: {
    q: string;
    prev_condition?: Record<string, unknown> | null;
    prev_filters?: ScreenFilters | null;
    prev_sort_by?: string;
    prev_summary?: AIChatPrevSummary | string | ScreenSummary | null;
    market?: string;
    limit?: number;
  }) {
    return this.call<AIQueryResp>("POST", "/api/v1/ai/chat", { body: req, timeoutMs: 30_000 });
  }

  /** 近 N 天日均命中频次预览（POST /api/v1/ai/preview-frequency，冻结契约） */
  aiPreviewFrequency(input: AIFrequencyPreviewInput) {
    return this.call<AIFrequencyPreviewResp>("POST", "/api/v1/ai/preview-frequency", {
      body: input,
      timeoutMs: 30_000,
    });
  }

  aiMeta(opts?: RequestOptions) {
    return this.call<AIMeta>("GET", "/api/v1/ai/meta", opts);
  }

  /** 条件直查（B29 + docs/14 P2 编排器执行口）：积木编译出的条件跳过 LLM 直接筛 CK */
  aiScreen(
    condition: Record<string, unknown>,
    limit = 50,
    opts?: { market?: string; sortBy?: string; filters?: ScreenFilters },
  ) {
    return this.call<AIQueryResp>("POST", "/api/v1/ai/screen", {
      body: {
        condition,
        limit,
        ...(opts?.market ? { market: opts.market } : {}),
        ...(opts?.sortBy ? { sort_by: opts.sortBy } : {}),
        ...(opts?.filters && Object.keys(opts.filters).length > 0 ? { filters: opts.filters } : {}),
      },
    });
  }

  // ---- rules ----
  listRules(opts?: RequestOptions) {
    return this.call<AlertRule[]>("GET", "/api/v1/rules", opts);
  }

  createRule(rule: AlertRule) {
    return this.call<AlertRule>("POST", "/api/v1/rules", { body: rule });
  }

  updateRule(id: string, rule: AlertRule) {
    return this.call<AlertRule>("PUT", `/api/v1/rules/${id}`, { body: rule });
  }

  updateRuleStatus(id: string, status: number) {
    return this.call<AlertRule>("PATCH", `/api/v1/rules/${id}/status`, { body: { status } });
  }

  deleteRule(id: string) {
    return this.call<void>("DELETE", `/api/v1/rules/${id}`);
  }

  /** 规则即时试跑（基于当前 Redis 快照评估，不落库/不触发推送） */
  dryRunRule(input: DryRunRuleInput) {
    return this.call<DryRunRuleResp>("POST", "/api/v1/rules/dry-run", { body: input, timeoutMs: 15_000 });
  }

  /** 批量启停规则（单次上限 50 条，服务端校验） */
  batchToggleRules(ids: readonly string[], status: number) {
    return this.call<BatchToggleRulesResp>("POST", "/api/v1/rules/batch-status", {
      body: { ids, status },
    });
  }

  // ---- alerts 补拉（docs/04 §6：GET /alerts?cursor=&limit=，返回未 ACK 且未过期的投递） ----
  pullAlerts(cursor = 0, limit = 50, opts?: RequestOptions) {
    const q = new URLSearchParams({ cursor: String(cursor), limit: String(limit) });
    return this.call<{ items: AlertRecord[]; next_cursor: number }>("GET", `/api/v1/alerts?${q}`, opts);
  }

  ackAlert(deliveryId: string) {
    return this.call<{ updated: boolean }>("POST", "/api/v1/alerts/ack", { body: { delivery_id: deliveryId } });
  }

  // ---- 策略雷达（动态选股池 Hook，docs/14 P2-3） ----
  listRadars(opts?: RequestOptions) {
    return this.call<StrategyRadar[]>("GET", "/api/v1/radars", opts);
  }

  createRadar(input: CreateRadarInput) {
    return this.call<StrategyRadar>("POST", "/api/v1/radars", { body: input });
  }

  updateRadar(id: string, body: CreateRadarInput) {
    return this.call<StrategyRadar>("PUT", `/api/v1/radars/${id}`, { body });
  }

  updateRadarStatus(id: string, status: number) {
    return this.call<StrategyRadar>("PATCH", `/api/v1/radars/${id}/status`, { body: { status } });
  }

  deleteRadar(id: string) {
    return this.call<void>("DELETE", `/api/v1/radars/${id}`);
  }

  runRadar(id: string) {
    return this.call<RadarRunOutcome>("POST", `/api/v1/radars/${id}/run`, { timeoutMs: 25_000 });
  }

  listRadarLogs(id: string, opts?: RequestOptions) {
    return this.call<RadarTriggerLog[]>("GET", `/api/v1/radars/${id}/logs`, opts);
  }

  replayRadarLog(radarId: string, logId: string) {
    return this.call<{ delivered: boolean; statusCode?: number; latencyMs?: number; errorMsg?: string }>(
      "POST",
      `/api/v1/radars/${radarId}/logs/${logId}/replay`,
      { timeoutMs: 15_000 },
    );
  }

  // ---- 多端点 Hook 管理（docs/14 P3-1 / P3-2） ----
  listHookEndpoints(opts?: RequestOptions) {
    return this.call<WebhookEndpointView[]>("GET", "/api/v1/hooks/endpoints", opts);
  }

  createHookEndpoint(input: WebhookEndpointInput) {
    return this.call<WebhookEndpointView>("POST", "/api/v1/hooks/endpoints", { body: input });
  }

  updateHookEndpoint(id: string, input: WebhookEndpointInput) {
    return this.call<WebhookEndpointView>("PUT", `/api/v1/hooks/endpoints/${id}`, { body: input });
  }

  /** 兼容别名（与 updateHookEndpoint 等价）。 */
  updateWebhookEndpoint(id: string, input: WebhookEndpointInput) {
    return this.updateHookEndpoint(id, input);
  }

  deleteHookEndpoint(id: string) {
    return this.call<void>("DELETE", `/api/v1/hooks/endpoints/${id}`);
  }

  testHookEndpoint(id: string) {
    return this.call<HookTestResp>("POST", `/api/v1/hooks/endpoints/${id}/test`, { timeoutMs: 15_000 });
  }

  /** Mustache 模板实时预览（纯内存基于内置模拟行情渲染，不发起真实外网请求） */
  previewWebhookTemplate(template: WebhookTemplatePreviewInput): Promise<WebhookTemplatePreviewResp>;
  previewWebhookTemplate(template: string, endpointType?: WebhookEndpointType): Promise<WebhookTemplatePreviewResp>;
  previewWebhookTemplate(
    template: WebhookTemplatePreviewInput | string,
    endpointType: WebhookEndpointType = "webhook",
  ) {
    const body: WebhookTemplatePreviewInput =
      typeof template === "string" ? { endpointType, templateBody: template } : template;
    return this.call<WebhookTemplatePreviewResp>("POST", "/api/v1/hooks/endpoints/preview-template", {
      body,
      timeoutMs: 15_000,
    });
  }

  // ---- 开发者 Webhook 与 IM 渠道绑定（docs/14 P1-4 / P2-4） ----
  getDeveloperConfig(opts?: RequestOptions) {
    return this.call<DeveloperConfigView>("GET", "/api/v1/developer/config", opts);
  }

  createDeveloperConfig(pushMode: "ws" | "webhook", hookUrl: string) {
    return this.call<{ access_key: string; app_secret: string; push_mode: string }>(
      "POST",
      "/api/v1/developer/config",
      { body: { pushMode, hookUrl } },
    );
  }

  rotateDeveloperConfig() {
    return this.call<{ access_key: string; app_secret: string }>("POST", "/api/v1/developer/config/rotate");
  }

  updateDeveloperPush(pushMode: "ws" | "webhook", hookUrl: string) {
    return this.call<void>("PUT", "/api/v1/developer/config/push", { body: { pushMode, hookUrl } });
  }

  testDeveloperHook() {
    return this.call<HookTestResp>("POST", "/api/v1/developer/config/test", { timeoutMs: 15_000 });
  }

  updateWebhookBindings(body: { dingtalk?: string; feishu?: string; channelDefault?: string }) {
    return this.call<void>("PUT", "/api/v1/me/bindings/webhooks", { body });
  }
}

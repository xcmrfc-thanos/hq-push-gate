import type {
  AIChatPrevSummary,
  AIFrequencyPreviewInput,
  AIFrequencyPreviewResp,
  AIMeta,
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
  StrategyRadar,
  SymbolScore,
  WebhookEndpoint,
  WebhookEndpointInput,
  WebhookTemplatePreviewInput,
  WebhookTemplatePreviewResp,
} from "@hq/shared";
import ky, { type KyInstance, type Options } from "ky";
import { ApiError, isUnauthorized, readEnvelope } from "./envelope";
import type {
  ApiClientOptions,
  AuthHandlers,
  AuthSession,
  DeleteAccountResp,
  LogoutResp,
  MyDataExport,
  PlanView,
  RequestOptions,
} from "./http-types";

export type {
  ApiClientOptions,
  AuthHandlers,
  AuthSession,
  DeleteAccountResp,
  LogoutResp,
  MyDataExport,
  PlanView,
  RequestOptions,
};

type Method = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

interface CallOptions extends RequestOptions {
  body?: unknown;
  timeoutMs?: number;
  /** 登录/注册等匿名接口：不带 Authorization、不触发换发 */
  anonymous?: boolean;
  /** 跳过 401 换发与 onUnauthorized（如 logout 接口携带当前 Bearer，但过期时不刷新会话） */
  skipRefresh?: boolean;
}

const REFRESH_PATH = "/api/v1/auth/refresh";

/** 标记由 ApiClient 发起且具备 401 自动换发重放能力的首次请求（零自定义 HTTP Header，无 CORS 副作用）。 */
const autoRefreshableRequests = new WeakSet<Request>();

/** 判断 fetch 请求是否由 ApiClient 发起且可自动换发恢复（供 RUM 跳过中间态 401 上报）。 */
export function isAutoRefreshableRequest(input: RequestInfo | URL): boolean {
  return typeof Request !== "undefined" && input instanceof Request && autoRefreshableRequests.has(input);
}

/**
 * REST 客户端（docs/architecture/03-data-and-contracts.md §6）：统一信封解析、Bearer 注入、401 单飞换发后重放一次。
 * 重试交给 TanStack Query（ky retry=0），避免两层重试叠加。
 */
export class ApiClient {
  private readonly http: KyInstance;
  private readonly baseUrl: string;
  private readonly auth?: AuthHandlers;
  private readonly onRefreshed401?: ApiClientOptions["onRefreshed401"];
  private readonly onUnrecovered401?: ApiClientOptions["onUnrecovered401"];
  private refreshing: Promise<boolean> | null = null;

  constructor(options: ApiClientOptions = {}) {
    this.baseUrl = (options.baseUrl ?? "").replace(/\/$/, "");
    this.auth = options.auth;
    this.onRefreshed401 = options.onRefreshed401;
    this.onUnrecovered401 = options.onUnrecovered401;
    this.http = ky.create({
      timeout: options.timeoutMs ?? 10_000,
      retry: 0,
      throwHttpErrors: false,
      ...(options.fetch ? { fetch: options.fetch } : {}),
    });
  }

  private async call<T>(method: Method, path: string, opts: CallOptions = {}, retried = false): Promise<T> {
    const token = opts.anonymous ? null : (this.auth?.getAccessToken() ?? null);
    const canRefresh = Boolean(this.auth && !opts.anonymous && !opts.skipRefresh && !retried);
    const init: Options = { method };
    if (opts.body !== undefined) init.json = opts.body;
    if (opts.timeoutMs !== undefined) init.timeout = opts.timeoutMs;
    if (opts.signal) init.signal = opts.signal;
    if (token) init.headers = { Authorization: `Bearer ${token}` };
    if (canRefresh) {
      init.hooks = {
        beforeRequest: [
          (request) => {
            autoRefreshableRequests.add(request);
          },
        ],
      };
    }

    const resp = await this.http(this.baseUrl + path, init);
    const env = await readEnvelope<T>(resp);
    if (isUnauthorized(resp.status, env.code) && canRefresh) {
      if (await this.renew(token)) {
        this.onRefreshed401?.({ method, path });
        return this.call<T>(method, path, opts, true);
      }
      this.onUnrecovered401?.({ method, path, status: resp.status });
      this.auth?.onUnauthorized();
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

  /** 一次性 WS 票据（POST /api/v1/auth/ws-ticket）：避免长效 JWT 进入 WS URL Query。 */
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

  /** 登出：带当前 Bearer + refreshToken，服务端吊销 access jti 与 refresh；401 时不触发 token 换发。 */
  logout() {
    const refreshToken = this.auth?.getRefreshToken();
    return this.call<LogoutResp>("POST", "/api/v1/auth/logout", {
      body: { ...(refreshToken ? { refresh_token: refreshToken } : {}) },
      skipRefresh: true,
    });
  }

  // ---- 个人中心 / 隐私（/api/v1/me/*） ----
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

  /** 历史 K 线（docs/architecture/03-data-and-contracts.md §6）：period 1/5 基期，15/30/60/1440 服务端由 1m 滚动。 */
  kline(market: string, symbol: string, period: number, limit = 500, opts?: RequestOptions) {
    const q = new URLSearchParams({ market, symbol, period: String(period), limit: String(limit) });
    return this.call<KlineBar[]>("GET", `/api/v1/quote/kline?${q}`, opts);
  }

  // ---- AI 选股（/api/v1/ai/*，schema v2 ADR-042） ----
  /** 多轮对话式选股：携带上一轮条件/过滤/排序/摘要增量编译并输出客观盘面总结 */
  aiChat(req: {
    q: string;
    prev_condition?: Record<string, unknown> | null;
    prev_filters?: ScreenFilters | null;
    prev_sort_by?: string;
    prev_summary?: AIChatPrevSummary | null;
    market?: string;
    limit?: number;
  }) {
    return this.call<AIQueryResp>("POST", "/api/v1/ai/chat", { body: req, timeoutMs: 30_000 });
  }

  /** 近 N 天日均命中频次预览（POST /api/v1/ai/preview-frequency） */
  aiPreviewFrequency(input: AIFrequencyPreviewInput, opts?: RequestOptions) {
    return this.call<AIFrequencyPreviewResp>("POST", "/api/v1/ai/preview-frequency", {
      ...opts,
      body: input,
      timeoutMs: 30_000,
    });
  }

  // ---- 标的日频 4 维度客观评分（/api/v1/scores/* & /api/v1/ai/scores/*） ----
  /** 单标评分与可选近 N 日走势（GET /api/v1/scores/{market}/{symbol}） */
  getSymbolScore(market: string, symbol: string, days?: number, opts?: RequestOptions) {
    const query = days !== undefined ? `?${new URLSearchParams({ days: String(days) })}` : "";
    return this.call<SymbolScore>(
      "GET",
      `/api/v1/scores/${encodeURIComponent(market)}/${encodeURIComponent(symbol)}${query}`,
      opts,
    );
  }

  /** 批量获取标的评分（POST /api/v1/scores/batch） */
  batchSymbolScores(market: string, symbols: readonly string[], opts?: RequestOptions) {
    return this.call<SymbolScore[]>("POST", "/api/v1/scores/batch", {
      ...opts,
      body: { market, symbols: [...symbols] },
    });
  }

  /** AI 评分详情（GET /api/v1/ai/scores/{market}/{symbol}） */
  aiGetSymbolScore(market: string, symbol: string, days?: number, opts?: RequestOptions) {
    const query = days !== undefined ? `?${new URLSearchParams({ days: String(days) })}` : "";
    return this.call<SymbolScore>(
      "GET",
      `/api/v1/ai/scores/${encodeURIComponent(market)}/${encodeURIComponent(symbol)}${query}`,
      opts,
    );
  }

  aiMeta(opts?: RequestOptions) {
    return this.call<AIMeta>("GET", "/api/v1/ai/meta", opts);
  }

  /** 条件直查（编排器执行口）：跳过 LLM 直接按结构化条件筛 ClickHouse */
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

  // ---- alerts 补拉（docs/architecture/03-data-and-contracts.md §6：GET /alerts?cursor=&limit=，返回未 ACK 且未过期的投递） ----
  pullAlerts(cursor = 0, limit = 50, opts?: RequestOptions) {
    const q = new URLSearchParams({ cursor: String(cursor), limit: String(limit) });
    return this.call<{ items: AlertRecord[]; next_cursor: number }>("GET", `/api/v1/alerts?${q}`, opts);
  }

  // ---- 策略雷达（动态选股池 Hook） ----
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

  // ---- 多端点 Hook 管理 ----
  listHookEndpoints(opts?: RequestOptions) {
    return this.call<WebhookEndpoint[]>("GET", "/api/v1/hooks/endpoints", opts);
  }

  createHookEndpoint(input: WebhookEndpointInput) {
    return this.call<WebhookEndpoint>("POST", "/api/v1/hooks/endpoints", { body: input });
  }

  updateHookEndpoint(id: string, input: WebhookEndpointInput) {
    return this.call<WebhookEndpoint>("PUT", `/api/v1/hooks/endpoints/${id}`, { body: input });
  }

  deleteHookEndpoint(id: string) {
    return this.call<void>("DELETE", `/api/v1/hooks/endpoints/${id}`);
  }

  testHookEndpoint(id: string) {
    return this.call<HookTestResp>("POST", `/api/v1/hooks/endpoints/${id}/test`, { timeoutMs: 15_000 });
  }

  /** Mustache 模板实时预览（纯内存基于内置模拟行情渲染，不发起真实外网请求） */
  previewWebhookTemplate(input: WebhookTemplatePreviewInput): Promise<WebhookTemplatePreviewResp> {
    return this.call<WebhookTemplatePreviewResp>("POST", "/api/v1/hooks/endpoints/preview-template", {
      body: input,
      timeoutMs: 15_000,
    });
  }

  // ---- 开发者 Webhook 与 IM 渠道绑定 ----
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

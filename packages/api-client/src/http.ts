import type { AIMeta, AIQueryResp, AlertRecord, AlertRule, KlineBar, QuoteSnapshot } from "@hq/shared";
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
  user_id: number;
  access_token: string;
  refresh_token: string;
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
  register(username: string, password: string) {
    return this.call<AuthSession>("POST", "/api/v1/auth/register", { body: { username, password }, anonymous: true });
  }

  login(username: string, password: string) {
    return this.call<AuthSession>("POST", "/api/v1/auth/login", { body: { username, password }, anonymous: true });
  }

  // ---- quote ----
  snapshot(market: string, symbols: readonly string[], opts?: RequestOptions) {
    const q = new URLSearchParams({ market, symbols: symbols.join(",") });
    return this.call<QuoteSnapshot[]>("GET", `/api/v1/quote/snapshot?${q}`, opts);
  }

  /** 历史K线（docs/04 §6）：period 1/5 基期，15/30/60/1440 服务端由 1m 滚动。 */
  kline(market: string, symbol: string, period: number, limit = 500, opts?: RequestOptions) {
    const q = new URLSearchParams({ market, symbol, period: String(period), limit: String(limit) });
    return this.call<KlineBar[]>("GET", `/api/v1/quote/kline?${q}`, opts);
  }

  // ---- ai 选股（docs/04 §6：/api/v1/ai/*，schema v2 ADR-042） ----
  /** NL2Condition 走 LLM，超时放宽到 30s */
  aiQuery(q: string, limit = 50) {
    return this.call<AIQueryResp>("POST", "/api/v1/ai/query", { body: { q, limit }, timeoutMs: 30_000 });
  }

  aiMeta(opts?: RequestOptions) {
    return this.call<AIMeta>("GET", "/api/v1/ai/meta", opts);
  }

  /** 条件直查（B29 编排器执行口）：积木编译出的条件跳过 LLM 直接筛 CK */
  aiScreen(condition: Record<string, unknown>, limit = 50) {
    return this.call<AIQueryResp>("POST", "/api/v1/ai/screen", { body: { condition, limit } });
  }

  // ---- rules ----
  listRules(opts?: RequestOptions) {
    return this.call<AlertRule[]>("GET", "/api/v1/rules", opts);
  }

  createRule(rule: AlertRule) {
    return this.call<AlertRule>("POST", "/api/v1/rules", { body: rule });
  }

  updateRule(id: number, rule: AlertRule) {
    return this.call<AlertRule>("PUT", `/api/v1/rules/${id}`, { body: rule });
  }

  updateRuleStatus(id: number, status: number) {
    return this.call<AlertRule>("PATCH", `/api/v1/rules/${id}/status`, { body: { status } });
  }

  deleteRule(id: number) {
    return this.call<void>("DELETE", `/api/v1/rules/${id}`);
  }

  // ---- alerts 补拉（docs/04 §6：GET /alerts?cursor=&limit=，返回未 ACK 且未过期的投递） ----
  pullAlerts(cursor = 0, limit = 50, opts?: RequestOptions) {
    const q = new URLSearchParams({ cursor: String(cursor), limit: String(limit) });
    return this.call<{ items: AlertRecord[]; next_cursor: number }>("GET", `/api/v1/alerts?${q}`, opts);
  }

  ackAlert(deliveryId: string) {
    return this.call<{ updated: boolean }>("POST", "/api/v1/alerts/ack", { body: { delivery_id: deliveryId } });
  }
}

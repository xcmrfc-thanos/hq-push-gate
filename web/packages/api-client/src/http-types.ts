// ApiClient 请求配置与基础鉴权响应类型。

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
  /** JSON 请求默认超时（默认 10s） */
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

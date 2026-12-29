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
  /** 401 经自动换发并准备重放时的通知钩子（不视为未处理失败） */
  onRefreshed401?: (info: { method: string; path: string }) => void;
  /** 401 换发失败且未恢复时的通知钩子（供 RUM 补报真实鉴权失败） */
  onUnrecovered401?: (info: { method: string; path: string; status: number }) => void;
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

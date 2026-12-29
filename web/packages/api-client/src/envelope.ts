import type { ApiEnvelope } from "@hq/shared";

/** 业务错误码：access 过期/无效（docs/architecture/05-security-and-api.md §3 注册表） */
export const UNAUTHORIZED_CODE = 40101;
/** 响应体不是 {code,msg,data} 信封（网关拦截 / FastAPI 校验错误 / 上游 HTML 502 等） */
export const NON_ENVELOPE_CODE = -1;

/** 统一 API 错误：HTTP 状态 + 业务码 + 服务端原始信息（展示层经 errorMessage 本地化，不直接展示）。 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: number;

  constructor(status: number, code: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

export function isUnauthorized(status: number, code: number): boolean {
  return code === UNAUTHORIZED_CODE || status === 401;
}

function isEnvelope(v: unknown): v is ApiEnvelope<unknown> {
  return typeof v === "object" && v !== null && typeof (v as { code?: unknown }).code === "number";
}

function pickMessage(v: unknown): string | undefined {
  if (typeof v !== "object" || v === null) return undefined;
  const o = v as Record<string, unknown>;
  for (const k of ["msg", "message", "detail", "error"]) {
    if (typeof o[k] === "string" && o[k]) return o[k] as string;
  }
  return undefined;
}

/** 读取响应为信封；非 JSON / 非信封响应归一为 NON_ENVELOPE_CODE，绝不抛 SyntaxError。 */
export async function readEnvelope<T>(resp: Response): Promise<ApiEnvelope<T>> {
  const text = await resp.text();
  let raw: unknown;
  try {
    raw = text ? JSON.parse(text) : undefined;
  } catch {
    raw = undefined;
  }
  if (isEnvelope(raw)) {
    return { code: raw.code, msg: raw.msg ?? "", data: raw.data as T | undefined };
  }
  return { code: NON_ENVELOPE_CODE, msg: pickMessage(raw) ?? `HTTP ${resp.status}` };
}

/** 信封 → 数据；code≠0 抛 ApiError。 */
export async function unwrapEnvelope<T>(resp: Response): Promise<T> {
  const env = await readEnvelope<T>(resp);
  if (env.code !== 0) throw new ApiError(resp.status, env.code, env.msg || `api error code=${env.code}`);
  return env.data as T;
}

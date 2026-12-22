import { useInvalidatingMutation } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { call } from "@/shared/api/client";

/** 管理端用户治理（SPEC §1.5 冻结契约：GET /api/v1/admin/users + POST .../disable|enable）。 */
export interface AdminUser {
  id: string;
  username: string;
  email: string;
  phone: string;
  role: string;
  /** 1 = 正常，0 = 已禁用 */
  status: 0 | 1;
  planType: string;
  createdAt: string | number | null;
  lastLoginAt: string | number | null;
}

export interface AdminUsersPage {
  items: AdminUser[];
  total: number;
}

export interface AdminUsersQuery {
  keyword: string;
  /** "" = 全部；"1" = 正常；"0" = 已禁用 */
  status: "" | "0" | "1";
  limit: number;
  offset: number;
}

export const USERS_KEY = ["admin", "users"] as const;

type RawRecord = Record<string, unknown>;

const rec = (v: unknown): RawRecord => (typeof v === "object" && v !== null ? (v as RawRecord) : {});

const str = (...vals: unknown[]): string => {
  for (const v of vals) {
    if (typeof v === "string" && v.trim() !== "") return v.trim();
    if (typeof v === "number" && Number.isFinite(v)) return String(v);
  }
  return "";
};

const time = (...vals: unknown[]): string | number | null => {
  for (const v of vals) {
    if (typeof v === "number" && Number.isFinite(v) && v > 0) return v;
    if (typeof v === "string" && v.trim() !== "") return v.trim();
  }
  return null;
};

/** 兼容后端 1/0、true/false、active/disabled 等状态表达。 */
export function normalizeUserStatus(raw: unknown): 0 | 1 {
  if (typeof raw === "boolean") return raw ? 1 : 0;
  if (typeof raw === "number") return raw === 1 ? 1 : 0;
  if (typeof raw === "string") {
    const s = raw.trim().toLowerCase();
    if (["1", "active", "enabled", "normal", "ok"].includes(s)) return 1;
    if (["0", "disabled", "inactive", "banned", "blocked"].includes(s)) return 0;
    const n = Number(s);
    if (Number.isFinite(n)) return n === 1 ? 1 : 0;
  }
  return 1;
}

export function normalizeUser(raw: unknown): AdminUser {
  const u = rec(raw);
  return {
    id: str(u.id, u.user_id, u.userId, u.uid),
    username: str(u.username, u.name, u.nickname),
    email: str(u.email),
    phone: str(u.phone, u.phone_masked),
    role: str(u.role) || "USER",
    status: normalizeUserStatus(u.status ?? (u.disabled === true ? 0 : undefined)),
    planType: str(u.plan_type, u.planType, rec(u.vip).plan_type, rec(u.vip).planType),
    createdAt: time(u.created_at, u.createdAt, u.created),
    lastLoginAt: time(u.last_login_at, u.lastLoginAt, u.last_login, u.last_login_time),
  };
}

/** 裸数组无 total 时按偏移量推算总数：满页则至少还有下一页（+1 探测），否则即末页。 */
export function estimateUsersTotal(offset: number, count: number, limit: number): number {
  return offset + count + (limit > 0 && count === limit ? 1 : 0);
}

/** 列表响应兼容 {items,total,...} / {users,total} / 直接数组，避免跨切片形态波动导致白屏或无法翻页。 */
export function normalizeUsersPage(raw: unknown, offset = 0, limit = 20): AdminUsersPage {
  if (Array.isArray(raw)) {
    const items = raw.map(normalizeUser);
    return { items, total: estimateUsersTotal(offset, items.length, limit) };
  }
  const body = rec(raw);
  const list = [body.items, body.users, body.list, body.rows, body.data].find(Array.isArray);
  const items = Array.isArray(list) ? list.map(normalizeUser) : [];
  const totalRaw = body.total ?? body.count ?? body.total_count ?? body.totalCount;
  const totalNum = typeof totalRaw === "number" ? totalRaw : Number(totalRaw);
  const hasTotal = totalRaw !== undefined && totalRaw !== null && totalRaw !== "";
  return {
    items,
    total:
      hasTotal && Number.isFinite(totalNum) && totalNum >= 0
        ? totalNum
        : estimateUsersTotal(offset, items.length, limit),
  };
}

/** 组装列表查询参数（空值不下发，遵守冻结契约参数名）。 */
export function buildUsersQuery(q: AdminUsersQuery): Record<string, string> {
  const params: Record<string, string> = {
    limit: String(q.limit),
    offset: String(q.offset),
  };
  const keyword = q.keyword.trim();
  if (keyword !== "") params.keyword = keyword;
  if (q.status === "0" || q.status === "1") params.status = q.status;
  return params;
}

export const useUsers = (q: AdminUsersQuery) =>
  useQuery({
    queryKey: [...USERS_KEY, q.keyword.trim(), q.status, q.limit, q.offset] as const,
    queryFn: ({ signal }) => call<unknown>("/biz", "/api/v1/admin/users", { searchParams: buildUsersQuery(q), signal }),
    select: (d) => normalizeUsersPage(d, q.offset, q.limit),
    placeholderData: (prev) => prev,
  });

export const useDisableUser = () =>
  useInvalidatingMutation(
    (id: string) => call<unknown>("/biz", `/api/v1/admin/users/${encodeURIComponent(id)}/disable`, { method: "POST" }),
    [USERS_KEY],
  );

export const useEnableUser = () =>
  useInvalidatingMutation(
    (id: string) => call<unknown>("/biz", `/api/v1/admin/users/${encodeURIComponent(id)}/enable`, { method: "POST" }),
    [USERS_KEY],
  );

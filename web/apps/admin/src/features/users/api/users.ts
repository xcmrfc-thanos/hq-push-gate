import { useInvalidatingMutation } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { call } from "@/shared/api/client";

/** 管理端用户摘要（严格对齐 biz-service AdminService.AdminUserSummary）。 */
export interface AdminUser {
  id: string;
  username: string;
  email: string;
  phone: string;
  /** 1 = 正常，0 = 已禁用 */
  status: 0 | 1;
  createdAt: string | number | null;
}

/** 管理端用户分页响应（严格对齐 biz-service AdminService.UserPage）。 */
export interface AdminUsersPage {
  items: AdminUser[];
  total: number;
  limit: number;
  offset: number;
}

/** 禁用/启用操作响应。 */
export interface AdminUserStatusResp {
  id: string;
  status: 0 | 1;
}

export interface AdminUsersQuery {
  keyword: string;
  /** "" = 全部；"1" = 正常；"0" = 已禁用 */
  status: "" | "0" | "1";
  limit: number;
  offset: number;
}

export const USERS_KEY = ["admin", "users"] as const;

/** 组装列表查询参数（空值不下发）。 */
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
    queryFn: ({ signal }) =>
      call<AdminUsersPage>("/biz", "/api/v1/admin/users", { searchParams: buildUsersQuery(q), signal }),
    placeholderData: (prev) => prev,
  });

export const useDisableUser = () =>
  useInvalidatingMutation(
    (id: string) =>
      call<AdminUserStatusResp>("/biz", `/api/v1/admin/users/${encodeURIComponent(id)}/disable`, { method: "POST" }),
    [USERS_KEY],
  );

export const useEnableUser = () =>
  useInvalidatingMutation(
    (id: string) =>
      call<AdminUserStatusResp>("/biz", `/api/v1/admin/users/${encodeURIComponent(id)}/enable`, { method: "POST" }),
    [USERS_KEY],
  );

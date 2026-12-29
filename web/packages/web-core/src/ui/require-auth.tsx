import { Navigate, Outlet, useLocation } from "react-router-dom";
import type { SessionStore } from "../session";

export interface RequireAuthProps {
  session: SessionStore;
  loginPath?: string;
}

/** 共享登录守卫（PC/H5 共用）：未登录跳登录页并记录回跳地址；会话清空时自动重定向。 */
export function RequireAuth({ session, loginPath = "/login" }: RequireAuthProps) {
  const token = session((s) => s.accessToken);
  const location = useLocation();
  if (!token) {
    return <Navigate to={loginPath} replace state={{ from: location.pathname + location.search }} />;
  }
  return <Outlet />;
}

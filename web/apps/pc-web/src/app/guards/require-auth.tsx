import { Navigate, Outlet, useLocation } from "react-router-dom";
import { session } from "@/shared/api";

/** 未登录跳登录页并带回跳地址；会话被清空（换发失败/登出）时随 store 变化自动跳转。 */
export function RequireAuth() {
  const token = session((s) => s.accessToken);
  const location = useLocation();
  if (!token) return <Navigate to="/login" replace state={{ from: location.pathname + location.search }} />;
  return <Outlet />;
}

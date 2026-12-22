import { Navigate, Outlet, useLocation } from "react-router-dom";
import { session } from "@/shared/api";

export function RequireAuth() {
  const token = session((s) => s.accessToken);
  const location = useLocation();
  if (!token) return <Navigate to="/login" replace state={{ from: location.pathname + location.search }} />;
  return <Outlet />;
}

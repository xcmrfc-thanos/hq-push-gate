import { NavBar, TabBar } from "antd-mobile";
import { Outlet, useLocation, useNavigate } from "react-router-dom";
import { queryClient, session, useUnreadAlertCount } from "@/shared/api";
import { tabRoutes } from "../router/route-manifest";

export function TabLayout() {
  const loc = useLocation();
  const nav = useNavigate();
  const unread = useUnreadAlertCount();

  const logout = () => {
    session.getState().clear();
    queryClient.clear();
  };

  return (
    <div className="tab-layout">
      <NavBar
        back={null}
        right={
          <button type="button" className="link-button" onClick={logout}>
            退出
          </button>
        }
      >
        智析平台
      </NavBar>
      <div className="tab-layout-body">
        <Outlet />
      </div>
      <TabBar activeKey={loc.pathname} onChange={(k) => nav(k)}>
        {tabRoutes.map((r) => (
          <TabBar.Item
            key={r.path}
            title={r.title}
            badge={r.badge === "unread-alerts" && unread > 0 ? (unread > 99 ? "99+" : unread) : undefined}
          />
        ))}
      </TabBar>
    </div>
  );
}

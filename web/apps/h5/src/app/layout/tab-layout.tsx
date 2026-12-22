import type { SocketState } from "@hq/api-client";
import { Dialog, NavBar, TabBar } from "antd-mobile";
import { Outlet, useLocation, useNavigate } from "react-router-dom";
import { api, queryClient, realtime, session, useUnreadAlertCount } from "@/shared/api";
import { tabRoutes } from "../router/route-manifest";

const WS_STATUS_TEXT: Record<SocketState, string> = {
  open: "实时行情已连接",
  connecting: "实时行情连接中…",
  closed: "实时行情已断开",
  auth_expired: "登录已过期，请重新登录",
};

const WS_STATUS_COLOR: Record<SocketState, { bg: string; fg: string; dot: string }> = {
  open: { bg: "#f6ffed", fg: "#237804", dot: "#52c41a" },
  connecting: { bg: "#fffbe6", fg: "#ad6800", dot: "#faad14" },
  closed: { bg: "#fff2f0", fg: "#a8071a", dot: "#ff4d4f" },
  auth_expired: { bg: "#fff2f0", fg: "#a8071a", dot: "#ff4d4f" },
};

export function TabLayout() {
  const loc = useLocation();
  const nav = useNavigate();
  const unread = useUnreadAlertCount();
  const connection = realtime.store((s) => s.connection);
  const colors = WS_STATUS_COLOR[connection];
  const activeKey =
    tabRoutes.find((r) => loc.pathname === r.path || loc.pathname.startsWith(`${r.path}/`))?.path ?? loc.pathname;

  const logout = async () => {
    await api.logout().catch(() => {});
    session.getState().clear();
    queryClient.clear();
  };

  const relogin = () => {
    session.getState().clear();
    queryClient.clear();
    nav("/login", { replace: true });
  };

  return (
    <div className="tab-layout">
      <output
        aria-live="polite"
        data-ws-state={connection}
        style={{
          display: "flex",
          alignItems: "center",
          gap: 6,
          padding: "3px 12px",
          fontSize: 12,
          lineHeight: "18px",
          background: colors.bg,
          color: colors.fg,
        }}
      >
        <span
          aria-hidden="true"
          style={{ width: 6, height: 6, borderRadius: "50%", background: colors.dot, flex: "none" }}
        />
        <span>{WS_STATUS_TEXT[connection]}</span>
      </output>
      <NavBar
        back={null}
        right={
          <button type="button" className="link-button" onClick={() => void logout()}>
            退出
          </button>
        }
      >
        智析平台
      </NavBar>
      <div className="tab-layout-body">
        <Outlet />
      </div>
      <TabBar activeKey={activeKey} onChange={(k) => nav(k)}>
        {tabRoutes.map((r) => (
          <TabBar.Item
            key={r.path}
            title={r.title}
            badge={r.badge === "unread-alerts" && unread > 0 ? (unread > 99 ? "99+" : unread) : undefined}
          />
        ))}
      </TabBar>
      <Dialog
        visible={connection === "auth_expired"}
        title="登录已过期"
        content="实时连接鉴权失败，请重新登录后继续接收行情与告警。"
        closeOnAction
        actions={[[{ key: "relogin", text: "重新登录", bold: true, onClick: relogin }]]}
      />
    </div>
  );
}

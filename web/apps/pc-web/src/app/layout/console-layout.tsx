import { Badge, Layout, Menu, Typography } from "antd";
import { useState } from "react";
import { Link, Outlet, useLocation, useNavigate } from "react-router-dom";
import { ThemeSwitch } from "@/features/preferences";
import { ConnectionState } from "@/features/realtime";
import { api, queryClient, session, useUnreadAlertCount } from "@/shared/api";
import { consoleRoutes } from "../router/route-manifest";

const { Header, Sider, Content } = Layout;

export function ConsoleLayout() {
  const nav = useNavigate();
  const loc = useLocation();
  const userId = session((s) => s.userId);
  const unread = useUnreadAlertCount();
  const [collapsed, setCollapsed] = useState(false);

  const logout = async () => {
    await api.logout().catch(() => {}); // 先吊销服务端 access/refresh token，失败不阻断本地登出
    session.getState().clear(); // 实时层随登录态断连并清空；守卫跳转登录页
    queryClient.clear(); // 丢弃上一个账号的服务端数据缓存
  };

  const items = consoleRoutes.map((r) => ({
    key: r.path,
    label:
      r.badge === "unread-alerts" ? (
        <Badge count={unread} offset={[8, 0]} size="small">
          <span style={{ color: "inherit" }}>{r.label}</span>
        </Badge>
      ) : (
        r.label
      ),
  }));

  return (
    <Layout style={{ minHeight: "100vh" }}>
      <Sider collapsible collapsed={collapsed} onCollapse={setCollapsed} theme="dark">
        <div style={{ padding: 16, fontWeight: 600, letterSpacing: 1 }}>
          {!collapsed && (
            <Link to="/" style={{ color: "#fff" }}>
              智析平台
            </Link>
          )}
        </div>
        <Menu theme="dark" mode="inline" selectedKeys={[loc.pathname]} items={items} onClick={(e) => nav(e.key)} />
      </Sider>
      <Layout>
        <Header
          style={{
            display: "flex",
            justifyContent: "flex-end",
            alignItems: "center",
            gap: 20,
            borderBottom: "1px solid rgba(128,128,128,0.15)",
          }}
        >
          <ConnectionState />
          <Typography.Text type="secondary">用户 #{userId ?? "-"}</Typography.Text>
          <ThemeSwitch />
          <Typography.Link onClick={() => void logout()}>退出登录</Typography.Link>
        </Header>
        <Content style={{ margin: 16 }}>
          <div key={loc.pathname} className="fade-in">
            <Outlet />
          </div>
        </Content>
      </Layout>
    </Layout>
  );
}

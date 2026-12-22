import { lazyPage } from "@hq/web-core";
import type { ComponentType, LazyExoticComponent } from "react";

export interface ConsoleRoute {
  path: string;
  label: string;
  component: LazyExoticComponent<ComponentType>;
  /** 菜单角标来源 */
  badge?: "unread-alerts";
}

/** 控制台路由的唯一声明处：路由表与侧边菜单都由此派生。 */
export const consoleRoutes: ConsoleRoute[] = [
  { path: "/market", label: "行情", component: lazyPage(() => import("@/features/market"), "MarketPage") },
  { path: "/ai", label: "AI 选股", component: lazyPage(() => import("@/features/screener"), "ScreenerPage") },
  { path: "/hooks", label: "Hooks 雷达", component: lazyPage(() => import("@/features/hooks"), "HooksPage") },
  { path: "/chart", label: "K线", component: lazyPage(() => import("@/features/chart"), "ChartPage") },
  {
    path: "/alerts",
    label: "告警",
    component: lazyPage(() => import("@/features/alerts"), "AlertsPage"),
    badge: "unread-alerts",
  },
  { path: "/rules", label: "规则", component: lazyPage(() => import("@/features/rules"), "RulesPage") },
  { path: "/account", label: "个人中心", component: lazyPage(() => import("@/features/session"), "AccountPage") },
];

export const DEFAULT_ROUTE = "/market";

export const LoginRoute = lazyPage(() => import("@/features/session"), "LoginPage");

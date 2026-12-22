import { lazyPage } from "@hq/web-core";
import type { ComponentType, LazyExoticComponent } from "react";

export interface TabRoute {
  path: string;
  title: string;
  component: LazyExoticComponent<ComponentType>;
  badge?: "unread-alerts";
}

/** 底部 Tab 路由的唯一声明处：路由表与 TabBar 都由此派生。 */
export const tabRoutes: TabRoute[] = [
  { path: "/quotes", title: "行情", component: lazyPage(() => import("@/features/quotes"), "QuotesPage") },
  { path: "/ai", title: "选股", component: lazyPage(() => import("@/features/screener"), "ScreenerPage") },
  {
    path: "/alerts",
    title: "告警",
    component: lazyPage(() => import("@/features/alerts"), "AlertsPage"),
    badge: "unread-alerts",
  },
];

export const DEFAULT_ROUTE = "/quotes";

export const LoginRoute = lazyPage(() => import("@/features/session"), "LoginPage");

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
  { path: "/rules", title: "规则", component: lazyPage(() => import("@/features/rules"), "RulesPage") },
  {
    path: "/alerts",
    title: "告警",
    component: lazyPage(() => import("@/features/alerts"), "AlertsPage"),
    badge: "unread-alerts",
  },
];

/** 轻量 K 线查看：由行情卡片点击进入，不单独占用底部 Tab。 */
export const klineRoute: TabRoute = {
  path: "/quotes/kline",
  title: "K线",
  component: lazyPage(() => import("@/features/quotes"), "KlinePage"),
};

/** 受保护区域全部内容路由：底部 Tab 路由 + 非 Tab 的二级页面。 */
export const contentRoutes: TabRoute[] = [...tabRoutes, klineRoute];

export const DEFAULT_ROUTE = "/quotes";

export const LoginRoute = lazyPage(() => import("@/features/session"), "LoginPage");

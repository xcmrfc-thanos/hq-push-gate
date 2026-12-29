import { RequireAuth } from "@hq/web-core";
import { Suspense } from "react";
import { createBrowserRouter, Navigate } from "react-router-dom";
import { session } from "@/shared/api";
import { RouteFallback } from "@/shared/ui/route-fallback";
import { TabLayout } from "../layout/tab-layout";
import { ErrorPage } from "../pages/error-page";
import { contentRoutes, DEFAULT_ROUTE, LoginRoute } from "./route-manifest";

/** 生产部署在 /h5/ 下（vite base），路由 basename 随之对齐 */
const basename = import.meta.env.BASE_URL.replace(/\/$/, "") || "/";

export const router = createBrowserRouter(
  [
    {
      errorElement: <ErrorPage />,
      children: [
        {
          path: "/login",
          element: (
            <Suspense fallback={<RouteFallback />}>
              <LoginRoute />
            </Suspense>
          ),
        },
        {
          element: <RequireAuth session={session} loginPath="/login" />,
          children: [
            {
              path: "/",
              element: <TabLayout />,
              children: [
                { index: true, element: <Navigate to={DEFAULT_ROUTE} replace /> },
                ...contentRoutes.map(({ path, component: Page }) => ({
                  path,
                  element: (
                    <Suspense fallback={<RouteFallback />}>
                      <Page />
                    </Suspense>
                  ),
                })),
              ],
            },
          ],
        },
        { path: "*", element: <Navigate to={DEFAULT_ROUTE} replace /> },
      ],
    },
  ],
  { basename },
);

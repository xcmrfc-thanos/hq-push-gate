import { Suspense } from "react";
import { createBrowserRouter, Navigate } from "react-router-dom";
import { RouteFallback } from "@/shared/ui/route-fallback";
import { RequireAuth } from "../guards/require-auth";
import { ConsoleLayout } from "../layout/console-layout";
import { ErrorPage, NotFoundPage } from "../pages/error-pages";
import { consoleRoutes, DEFAULT_ROUTE, LoginRoute } from "./route-manifest";

export const router = createBrowserRouter([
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
        element: <RequireAuth />,
        children: [
          {
            path: "/",
            element: <ConsoleLayout />,
            children: [
              { index: true, element: <Navigate to={DEFAULT_ROUTE} replace /> },
              ...consoleRoutes.map(({ path, component: Page }) => ({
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
      { path: "*", element: <NotFoundPage /> },
    ],
  },
]);

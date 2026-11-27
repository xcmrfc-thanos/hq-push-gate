import { useRealtimeConnection } from "@hq/web-core";
import { QueryClientProvider } from "@tanstack/react-query";
import { App as AntdApp, ConfigProvider } from "antd";
import zhCN from "antd/locale/zh_CN";
import type { ReactNode } from "react";
import { useThemeMode } from "@/features/preferences";
import { queryClient, realtime, session } from "@/shared/api";
import { themeConfig } from "./theme";

/** 登录态驱动 WS 生命周期（挂在根部，登录页也在其下：登出即断连并清空实时数据）。 */
function RealtimeConnection() {
  useRealtimeConnection(realtime, session);
  return null;
}

export function AppProviders({ children }: { children: ReactNode }) {
  const mode = useThemeMode();
  return (
    <QueryClientProvider client={queryClient}>
      <ConfigProvider locale={zhCN} theme={themeConfig(mode)}>
        <AntdApp>
          <RealtimeConnection />
          {children}
        </AntdApp>
      </ConfigProvider>
    </QueryClientProvider>
  );
}

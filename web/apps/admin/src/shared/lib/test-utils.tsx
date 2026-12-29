import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import { App as AntdApp, ConfigProvider } from "antd";
import zhCN from "antd/locale/zh_CN";
import type { ReactNode } from "react";

/** 测试渲染包装：提供独立 QueryClient、中文 AntD 配置与 message 上下文。 */
export function renderAdmin(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return {
    client,
    ...render(
      <QueryClientProvider client={client}>
        <ConfigProvider locale={zhCN}>
          <AntdApp>{ui}</AntdApp>
        </ConfigProvider>
      </QueryClientProvider>,
    ),
  };
}

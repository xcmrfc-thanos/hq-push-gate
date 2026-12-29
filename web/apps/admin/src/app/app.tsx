import { ErrorBoundary, lazyPage } from "@hq/web-core";
import { QueryClientProvider } from "@tanstack/react-query";
import { Alert, App as AntdApp, ConfigProvider, Layout, Menu, Spin } from "antd";
import zhCN from "antd/locale/zh_CN";
import { Suspense } from "react";
import { BrowserRouter, Navigate, Route, Routes, useLocation, useNavigate } from "react-router-dom";
import { MetricsOverview } from "@/features/metrics";
import { queryClient } from "@/shared/api/client";
import { useInternalToken } from "@/shared/api/token";
import { TokenBox } from "./token-box";

const MailTab = lazyPage(() => import("@/features/channels/ui/mail-tab"), "MailTab");
const SmsTab = lazyPage(() => import("@/features/channels/ui/sms-tab"), "SmsTab");
const LlmTab = lazyPage(() => import("@/features/llm/ui/llm-tab"), "LlmTab");
const FewshotTab = lazyPage(() => import("@/features/fewshot/ui/fewshot-tab"), "FewshotTab");
const QualityTab = lazyPage(() => import("@/features/quality/ui/quality-tab"), "QualityTab");
const CommerceTab = lazyPage(() => import("@/features/commerce/ui/commerce-tab"), "CommerceTab");
const UsersTab = lazyPage(() => import("@/features/users/ui/users-tab"), "UsersTab");

const { Header, Content } = Layout;

const NAV_ITEMS = [
  { key: "/mail", label: "邮件渠道" },
  { key: "/sms", label: "短信渠道" },
  { key: "/llm", label: "LLM 渠道" },
  { key: "/fewshot", label: "示例语料" },
  { key: "/quality", label: "质量报表" },
  { key: "/users", label: "用户套餐" },
  { key: "/user-governance", label: "用户治理" },
];

function TabFallback() {
  return (
    <div style={{ display: "grid", placeItems: "center", minHeight: 200 }}>
      <Spin tip="模块加载中…" />
    </div>
  );
}

function Console() {
  const hasToken = useInternalToken((s) => s.token !== "");
  const navigate = useNavigate();
  const location = useLocation();
  return (
    <Layout style={{ minHeight: "100vh" }}>
      <Header style={{ display: "flex", alignItems: "center", gap: 16 }}>
        <div style={{ color: "#fff", fontSize: 16, whiteSpace: "nowrap" }}>智析平台 · 管理后台</div>
        {hasToken && (
          <Menu
            theme="dark"
            mode="horizontal"
            selectedKeys={[location.pathname]}
            items={NAV_ITEMS}
            onClick={({ key }) => navigate(key)}
            style={{ flex: 1, minWidth: 0 }}
          />
        )}
        <TokenBox />
      </Header>
      <Content style={{ padding: 24 }}>
        {hasToken ? (
          <ErrorBoundary>
            <MetricsOverview />
            <Suspense fallback={<TabFallback />}>
              <Routes>
                <Route path="/" element={<Navigate to="/mail" replace />} />
                <Route path="/mail" element={<MailTab />} />
                <Route path="/sms" element={<SmsTab />} />
                <Route path="/llm" element={<LlmTab />} />
                <Route path="/fewshot" element={<FewshotTab />} />
                <Route path="/quality" element={<QualityTab />} />
                <Route path="/users" element={<CommerceTab />} />
                <Route path="/user-governance" element={<UsersTab />} />
                <Route path="*" element={<Navigate to="/mail" replace />} />
              </Routes>
            </Suspense>
          </ErrorBoundary>
        ) : (
          <Alert type="warning" showIcon title="请先在右上角输入 X-Internal-Token" />
        )}
      </Content>
    </Layout>
  );
}

export function App() {
  return (
    <ErrorBoundary>
      <BrowserRouter>
        <QueryClientProvider client={queryClient}>
          <ConfigProvider locale={zhCN}>
            <AntdApp>
              <Console />
            </AntdApp>
          </ConfigProvider>
        </QueryClientProvider>
      </BrowserRouter>
    </ErrorBoundary>
  );
}

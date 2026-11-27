import { QueryClientProvider } from "@tanstack/react-query";
import { Alert, App as AntdApp, ConfigProvider, Layout, Tabs } from "antd";
import zhCN from "antd/locale/zh_CN";
import { MailTab, SmsTab } from "@/features/channels";
import { CommerceTab } from "@/features/commerce";
import { FewshotTab } from "@/features/fewshot";
import { LlmTab } from "@/features/llm";
import { QualityTab } from "@/features/quality";
import { queryClient } from "@/shared/api/client";
import { useInternalToken } from "@/shared/api/token";
import { TokenBox } from "./token-box";

const { Header, Content } = Layout;

const TABS = [
  { key: "mail", label: "邮件渠道", children: <MailTab /> },
  { key: "sms", label: "短信渠道", children: <SmsTab /> },
  { key: "llm", label: "LLM 渠道", children: <LlmTab /> },
  { key: "fewshot", label: "few-shot 样本", children: <FewshotTab /> },
  { key: "quality", label: "质量报表", children: <QualityTab /> },
  { key: "users", label: "用户套餐", children: <CommerceTab /> },
];

function Console() {
  const hasToken = useInternalToken((s) => s.token !== "");
  return (
    <Layout style={{ minHeight: "100vh" }}>
      <Header style={{ color: "#fff", fontSize: 16, display: "flex", alignItems: "center", gap: 16 }}>
        hq-push-gate 管理台（内网）
        <TokenBox />
      </Header>
      <Content style={{ padding: 24 }}>
        {hasToken ? (
          <Tabs destroyOnHidden items={TABS} />
        ) : (
          <Alert type="warning" showIcon title="请先在右上角输入 X-Internal-Token" />
        )}
      </Content>
    </Layout>
  );
}

export function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <ConfigProvider locale={zhCN}>
        <AntdApp>
          <Console />
        </AntdApp>
      </ConfigProvider>
    </QueryClientProvider>
  );
}

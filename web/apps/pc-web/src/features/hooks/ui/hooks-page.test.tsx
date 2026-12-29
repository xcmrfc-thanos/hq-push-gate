import type { WebhookEndpoint } from "@hq/shared";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { App as AntdApp, ConfigProvider } from "antd";
import zhCN from "antd/locale/zh_CN";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@/shared/api";
import { HooksPage } from "./hooks-page";

const endpoints: WebhookEndpoint[] = [
  {
    id: "ep-healthy",
    name: "健康飞书",
    endpointType: "feishu",
    url: "https://open.feishu.cn/hook/healthy",
    secretMasked: "********",
    templateBody: "",
    tradingHoursOnly: false,
    enabled: true,
    quietHoursJson: "",
    batchWindowSec: 0,
    healthStatus: "healthy",
    consecutiveFailures: 0,
    lastErrorAt: null,
  },
  {
    id: "ep-degraded",
    name: "降级Webhook",
    endpointType: "webhook",
    url: "https://a.test/hook",
    secretMasked: "********",
    templateBody: '{"symbol":"{{symbol}}","name":"{{name}}","pct":{{pct}}}',
    tradingHoursOnly: false,
    enabled: true,
    quietHoursJson: '{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}',
    batchWindowSec: 30,
    healthStatus: "degraded",
    consecutiveFailures: 10,
    lastErrorAt: "2026-02-01T10:00:00Z",
  },
];

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConfigProvider locale={zhCN}>
        <AntdApp>
          <MemoryRouter>
            <HooksPage />
          </MemoryRouter>
        </AntdApp>
      </ConfigProvider>
    </QueryClientProvider>,
  );
}

describe("HooksPage 多端点与开放平台页", () => {
  beforeEach(() => {
    Object.defineProperty(window, "ResizeObserver", {
      configurable: true,
      value: class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    });
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("展示端点健康度徽章、连续失败次数与一键测试恢复", async () => {
    vi.spyOn(api, "listRadars").mockResolvedValue([]);
    const listSpy = vi.spyOn(api, "listHookEndpoints").mockResolvedValue(endpoints);
    const testSpy = vi
      .spyOn(api, "testHookEndpoint")
      .mockResolvedValue({ delivered: true, status_code: 200, latency_ms: 12 });

    renderPage();
    fireEvent.click(screen.getByText("多端点 & 模板"));
    expect(await screen.findByText("降级Webhook")).toBeTruthy();
    await waitFor(() => expect(listSpy).toHaveBeenCalled());

    expect(screen.getAllByText("健康").length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText("降级")).toBeTruthy();
    expect(screen.getByText("连续失败 10 次")).toBeTruthy();
    expect(screen.getByText("无连续失败")).toBeTruthy();

    const degradedRow = screen.getByText("降级Webhook").closest("tr") as HTMLElement;
    fireEvent.click(within(degradedRow).getByText("测试恢复"));
    await waitFor(() => expect(testSpy).toHaveBeenCalledWith("ep-degraded"));
    await waitFor(() => expect(listSpy.mock.calls.length).toBeGreaterThanOrEqual(2));
    await waitFor(() => expect(screen.getByText(/端点已恢复健康/)).toBeTruthy());
  }, 20_000);

  it("编辑表单回填静默时段/聚合窗口、展示 12 个规范变量并实时预览，开放平台页已移除旧 IM 绑定卡片", async () => {
    vi.spyOn(api, "listRadars").mockResolvedValue([]);
    vi.spyOn(api, "listHookEndpoints").mockResolvedValue(endpoints);
    vi.spyOn(api, "getDeveloperConfig").mockResolvedValue({
      access_key: "ak_demo",
      app_secret: "sk_***",
      push_mode: "ws",
      hook_url: "",
    });

    renderPage();
    fireEvent.click(screen.getByText("多端点 & 模板"));
    const degradedName = await screen.findByText("降级Webhook");
    const degradedRow = degradedName.closest("tr") as HTMLElement;
    fireEvent.click(within(degradedRow).getByText(/编\s*辑/));

    expect(await screen.findByText("编辑端点 · 降级Webhook")).toBeTruthy();
    expect(screen.getByText("清除已保存密钥")).toBeTruthy();
    expect(screen.queryByText(/clearSecret/)).toBeNull();
    expect(screen.getByText(/\{\{event_type\}\}/)).toBeTruthy();
    expect(screen.getByText(/\{\{symbols_text\}\}/)).toBeTruthy();
    expect(screen.getByDisplayValue("22:00")).toBeTruthy();
    expect(screen.getByDisplayValue("08:00")).toBeTruthy();

    const preview = screen.getByTestId("hook-template-preview");
    expect(preview.textContent).toContain("最终 Webhook JSON");
    expect(preview.textContent).toContain("贵州茅台");
    expect(preview.textContent).toContain('"symbol": "600519"');

    const cancelBtn = document.querySelector(".ant-modal-footer .ant-btn-default");
    if (cancelBtn) fireEvent.click(cancelBtn);
    fireEvent.click(screen.getByText("开放平台 AK/SK"));
    expect(await screen.findByText("ak_demo")).toBeTruthy();
    expect(screen.queryByText("账号默认飞书 / 钉钉群机器人绑定")).toBeNull();
  }, 20_000);
});

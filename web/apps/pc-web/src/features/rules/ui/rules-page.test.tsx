import type { AlertRule } from "@hq/shared";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App as AntdApp } from "antd";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@/shared/api";
import { RulesPage } from "./rules-page";

const rules: AlertRule[] = [
  {
    id: "r1",
    market: "A_SHARE",
    symbol: "600519",
    ruleType: "INDICATOR",
    condition: '{"indicator":"LIMIT_UP","threshold":9.8}',
    cooldownSec: 60,
    status: 1,
    version: 1,
  },
  {
    id: "r2",
    market: "A_SHARE",
    symbol: "000001",
    ruleType: "INDICATOR",
    condition: '{"indicator":"AMPLITUDE","op":">","value":5.5}',
    cooldownSec: 30,
    status: 0,
    version: 2,
  },
];

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AntdApp>
        <RulesPage />
      </AntdApp>
    </QueryClientProvider>,
  );
}

describe("RulesPage", () => {
  beforeEach(() => {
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

  it("勾选后批量启用/暂停调用 batchToggleRules", async () => {
    vi.spyOn(api, "listRules").mockResolvedValue(rules);
    vi.spyOn(api, "listHookEndpoints").mockResolvedValue([]);
    const batchSpy = vi.spyOn(api, "batchToggleRules").mockResolvedValue({ updated: 1 });

    renderPage();
    await screen.findByText("600519");
    const checkboxes = screen.getAllByRole("checkbox");
    fireEvent.click(checkboxes[1]);
    expect(await screen.findByText("已选 1 条")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "批量启用" }));
    await waitFor(() => expect(batchSpy).toHaveBeenCalledWith(["r1"], 1));

    await screen.findByText("已选 0 条");
    fireEvent.click(screen.getAllByRole("checkbox")[2]);
    await screen.findByText("已选 1 条");
    fireEvent.click(screen.getByRole("button", { name: "批量暂停" }));
    await waitFor(() => expect(batchSpy).toHaveBeenCalledWith(["r2"], 0));
  });

  it("试跑 Dry-Run 展示实时快照与命中结果", async () => {
    vi.spyOn(api, "listRules").mockResolvedValue(rules);
    vi.spyOn(api, "listHookEndpoints").mockResolvedValue([]);
    const dryRunSpy = vi.spyOn(api, "dryRunRule").mockResolvedValue({
      matched: true,
      currentPrice: 12.34,
      currentPct: 9.98,
      currentVolume: 123456,
      currentAmount: 98765432,
      reason: "当前价已达到涨停阈值",
    });

    renderPage();
    await screen.findByText("600519");
    fireEvent.click(screen.getAllByRole("button", { name: "试跑 Dry-Run" })[0]);
    await waitFor(() =>
      expect(dryRunSpy).toHaveBeenCalledWith({
        market: "A_SHARE",
        symbol: "600519",
        ruleType: "INDICATOR",
        condition: '{"indicator":"LIMIT_UP","threshold":9.8}',
      }),
    );
    expect(await screen.findByText("立即命中")).toBeTruthy();
    expect(screen.getByText("12.34")).toBeTruthy();
    expect(screen.getByText("当前价已达到涨停阈值")).toBeTruthy();
  });

  it("克隆填充表单并以新增方式提交（不携带原规则 id）", async () => {
    vi.spyOn(api, "listRules").mockResolvedValue(rules);
    vi.spyOn(api, "listHookEndpoints").mockResolvedValue([]);
    const createSpy = vi.spyOn(api, "createRule").mockResolvedValue({ ...rules[1], id: "r3" });

    renderPage();
    await screen.findByText("600519");
    fireEvent.click(screen.getAllByRole("button", { name: /克\s*隆/ })[1]);
    await waitFor(() => expect((document.getElementById("symbol") as HTMLInputElement).value).toBe("000001"));

    fireEvent.click(screen.getByRole("button", { name: /新\s*增/ }));
    await waitFor(() => expect(createSpy).toHaveBeenCalled());
    const payload = createSpy.mock.calls[0]?.[0];
    expect(payload?.id).toBeUndefined();
    expect(payload?.symbol).toBe("000001");
    expect(JSON.parse(payload?.condition ?? "{}")).toEqual({ indicator: "AMPLITUDE", op: ">", value: 5.5 });
  });
});

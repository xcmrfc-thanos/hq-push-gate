import { ApiError } from "@hq/api-client";
import type { AlertRule } from "@hq/shared";
import { QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Dialog } from "antd-mobile";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, queryClient } from "@/shared/api";
import { toast } from "@/shared/ui/toast";
import { RulesPage } from "./rules-page";

const RULE: AlertRule = {
  id: "r1",
  market: "A_SHARE",
  symbol: "600000",
  ruleType: "PRICE_ABOVE",
  condition: '{"threshold":10}',
  cooldownSec: 60,
  status: 1,
  version: 3,
};

function renderRules() {
  return render(
    <QueryClientProvider client={queryClient}>
      <RulesPage />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  queryClient.clear();
  vi.spyOn(api, "listRules").mockResolvedValue([RULE]);
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  vi.restoreAllMocks();
});

describe("h5 RulesPage", () => {
  it("展示规则列表与中文条件描述", async () => {
    renderRules();
    expect(await screen.findByText("600000 · 价格高于")).toBeTruthy();
    expect(screen.getByText(/价格 > 10 元/)).toBeTruthy();
    expect(screen.getByText(/冷却 60s · v3/)).toBeTruthy();
  });

  it("启停开关调用 updateRuleStatus 并失效列表缓存", async () => {
    const updateSpy = vi.spyOn(api, "updateRuleStatus").mockResolvedValue({ ...RULE, status: 0 });
    renderRules();
    await screen.findByText("600000 · 价格高于");

    const toggle = document.querySelector('[role="switch"]') as HTMLElement;
    fireEvent.click(toggle);
    await waitFor(() => expect(updateSpy).toHaveBeenCalledWith("r1", 0));
    await waitFor(() => expect(api.listRules).toHaveBeenCalledTimes(2));
  });

  it("删除规则经确认后调用 deleteRule", async () => {
    const confirmSpy = vi.spyOn(Dialog, "confirm").mockResolvedValue(true);
    const deleteSpy = vi.spyOn(api, "deleteRule").mockResolvedValue(undefined);
    renderRules();
    await screen.findByText("600000 · 价格高于");

    fireEvent.click(screen.getByRole("button", { name: "删除" }));
    await waitFor(() => expect(confirmSpy).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(deleteSpy).toHaveBeenCalledWith("r1"));
  });

  it("取消删除时不调用 deleteRule", async () => {
    vi.spyOn(Dialog, "confirm").mockResolvedValue(false);
    const deleteSpy = vi.spyOn(api, "deleteRule").mockResolvedValue(undefined);
    renderRules();
    await screen.findByText("600000 · 价格高于");

    fireEvent.click(screen.getByRole("button", { name: "删除" }));
    await waitFor(() => expect(Dialog.confirm).toHaveBeenCalledTimes(1));
    expect(deleteSpy).not.toHaveBeenCalled();
  });

  it("加载失败展示重试入口并可重新请求", async () => {
    vi.mocked(api.listRules).mockRejectedValueOnce(new ApiError(400, 40000, "bad"));
    renderRules();
    expect(await screen.findByText("规则加载失败")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    expect(await screen.findByText("600000 · 价格高于")).toBeTruthy();
  });

  it("规则试跑调用 dryRunRule 并以弹窗展示实时快照对比结果", async () => {
    const dryRunSpy = vi.spyOn(api, "dryRunRule").mockResolvedValue({
      matched: true,
      currentPrice: 10.5,
      currentPct: 2.34,
      currentVolume: 123456,
      currentAmount: 1.2e8,
      reason: "现价 10.5 高于阈值 10",
    });
    renderRules();
    await screen.findByText("600000 · 价格高于");

    fireEvent.click(screen.getByRole("button", { name: "试跑" }));
    await waitFor(() =>
      expect(dryRunSpy).toHaveBeenCalledWith({
        market: "A_SHARE",
        symbol: "600000",
        ruleType: "PRICE_ABOVE",
        condition: '{"threshold":10}',
      }),
    );

    const result = await screen.findByTestId("dry-run-result");
    expect(result.textContent).toContain("命中");
    expect(result.textContent).toContain("当前价");
    expect(result.textContent).toContain("+2.34%");
    expect(result.textContent).toContain("现价 10.5 高于阈值 10");
  });

  it("规则试跑失败时提示错误且不展示结果弹窗", async () => {
    const errorSpy = vi.spyOn(toast, "error").mockImplementation(() => {});
    const dryRunSpy = vi.spyOn(api, "dryRunRule").mockRejectedValue(new ApiError(400, 40000, "bad"));
    renderRules();
    await screen.findByText("600000 · 价格高于");

    fireEvent.click(screen.getByRole("button", { name: "试跑" }));
    await waitFor(() => expect(dryRunSpy).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(errorSpy).toHaveBeenCalledTimes(1));
    expect(screen.queryByTestId("dry-run-result")).toBeNull();
  });

  it("规则试跑返回全 null 行情快照时安全渲染占位符 —", async () => {
    vi.spyOn(api, "dryRunRule").mockResolvedValue({
      matched: false,
      currentPrice: null,
      currentPct: null,
      currentVolume: null,
      currentAmount: null,
      reason: "暂无实时快照",
    });
    renderRules();
    await screen.findByText("600000 · 价格高于");

    fireEvent.click(screen.getByRole("button", { name: "试跑" }));
    const result = await screen.findByTestId("dry-run-result");
    expect(result.textContent).toContain("未命中");
    expect(result.textContent).toContain("当前价：—");
    expect(result.textContent).toContain("当前涨跌幅：—");
    expect(result.textContent).toContain("成交量：—");
    expect(result.textContent).toContain("成交额：—");
    expect(result.textContent).not.toContain("null");
    expect(result.textContent).not.toContain("NaN");
  });

  it("LIMIT_UP 规则通过共享 describeRule 展示中文标签且绝不渲染 LIMIT_UP > 0", async () => {
    vi.mocked(api.listRules).mockResolvedValue([
      {
        id: "r-limit-up",
        market: "A_SHARE",
        symbol: "000001",
        ruleType: "INDICATOR",
        condition: '{"indicator":"LIMIT_UP","op":">","value":0,"st":true}',
        cooldownSec: 60,
        status: 1,
      },
    ]);
    renderRules();
    expect(await screen.findByText("000001 · 指标")).toBeTruthy();
    expect(screen.getByText(/ST 涨停/)).toBeTruthy();
    expect(document.body.textContent).not.toContain("LIMIT_UP > 0");
  });
});

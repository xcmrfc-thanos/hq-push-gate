import { ApiError } from "@hq/api-client";
import type { AlertRule } from "@hq/shared";
import { QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Dialog } from "antd-mobile";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, queryClient } from "@/shared/api";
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
});

import type { AIMeta, AIQueryResp } from "@hq/shared";
import { watchlistStore } from "@hq/web-core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { App as AntdApp } from "antd";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@/shared/api";
import { useScreenerWorkbench } from "./use-screener-workbench";

const META: AIMeta = {
  condition_version: 2,
  groups: { max_depth: 2, max_items: 10 },
  sort_options: [{ value: "pct_desc", label: "涨幅由高到低" }],
  query_types: [
    {
      type: "PCT_CHANGE",
      label: "涨跌幅",
      rule_type: "PCT_CHANGE",
      fields: [
        { name: "threshold", label: "阈值", type: "float", ne: 0, ale: 100 },
        { name: "direction", label: "方向", type: "enum", values: ["up", "down", "both"] },
      ],
    },
  ],
};

const RESP: AIQueryResp = {
  condition: { type: "PCT_CHANGE", threshold: 3, direction: "up" },
  filters: { exclude_st: true, pe_max: 20 },
  sort_by: "pct_desc",
  market: "A_SHARE",
  symbols: [
    {
      symbol: "600519",
      name: "贵州茅台",
      board: "MAIN",
      last: 1688,
      pct: 3.25,
      volume: 100000,
      amount: 168800000,
      pe_ttm: 18.5,
    },
  ],
  summary: {
    total: 1,
    avg_pct: 3.25,
    up_count: 1,
    down_count: 0,
    total_amount: 168800000,
    top_gainer: { symbol: "600519", name: "贵州茅台", pct: 3.25 },
    top_industries: [{ name: "白酒", count: 1 }],
    highlights: ["白酒领涨"],
    disclaimer: "仅为客观统计",
  },
  condition_version: 2,
};

function createWrapper() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={qc}>
        <AntdApp>{children}</AntdApp>
      </QueryClientProvider>
    );
  };
}

describe("useScreenerWorkbench", () => {
  beforeEach(() => {
    localStorage.clear();
    watchlistStore.setState({
      groups: [{ id: "default", name: "默认分组", symbols: [] }],
      activeGroupId: "default",
    });
    vi.spyOn(api, "aiMeta").mockResolvedValue(META);
    vi.spyOn(api, "listHookEndpoints").mockResolvedValue([]);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("支持多轮对话、撤回、清空、批量加自选、CSV 导出与保存企业微信雷达", async () => {
    const chatSpy = vi.spyOn(api, "aiChat").mockResolvedValue(RESP);
    const radarSpy = vi.spyOn(api, "createRadar").mockResolvedValue({
      id: "rad-1",
      userId: "u1",
      name: "企微雷达",
      market: "A_SHARE",
      conditionJson: JSON.stringify(RESP.condition),
      sortBy: "pct_desc",
      intervalSec: 60,
      channelPrefer: "wecom",
      cooldownSec: 300,
      status: 1,
      lastHitCount: 0,
    });
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:csv");
    vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});

    const { result } = renderHook(() => useScreenerWorkbench(), { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.meta.data).toBeDefined());

    act(() => result.current.sendChat("涨幅超过3%"));
    await waitFor(() => expect(chatSpy).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(result.current.result?.symbols).toHaveLength(1));
    expect(result.current.bubbles).toHaveLength(2);
    expect(result.current.visibleExtraKeys).toContain("pe_ttm");

    // 批量加自选
    act(() => result.current.setSelectedRowKeys(["600519"]));
    act(() => result.current.addSelectedToWatchlist());
    expect(watchlistStore.getState().groups[0]?.symbols).toContain("A_SHARE:600519");

    // CSV 导出走共享 downloadTextFile
    act(() => result.current.exportCsv());
    expect(clickSpy).toHaveBeenCalledTimes(1);

    // 保存为策略雷达（支持 wecom 通道）
    act(() =>
      result.current.onSaveRadar({
        name: "企微雷达",
        intervalSec: 60,
        channelPrefer: "wecom",
        tradingHoursOnly: true,
      }),
    );
    await waitFor(() =>
      expect(radarSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          name: "企微雷达",
          channelPrefer: "wecom",
          market: "A_SHARE",
        }),
      ),
    );

    // 撤回与清空
    act(() => result.current.undoChat());
    expect(result.current.result).toBeNull();
    expect(result.current.bubbles).toHaveLength(0);

    act(() => result.current.setNl("test"));
    act(() => result.current.resetChat());
    expect(result.current.nl).toBe("");
    expect(result.current.cond).toBeNull();
  });

  it("移除单个过滤标签时立即重新选股", async () => {
    const screenSpy = vi.spyOn(api, "aiScreen").mockResolvedValue(RESP);
    const { result } = renderHook(() => useScreenerWorkbench(), { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.meta.data).toBeDefined());

    act(() => {
      result.current.applyTemplate({
        condition: { type: "PCT_CHANGE", threshold: 3, direction: "up" },
        filters: { exclude_st: true, pe_max: 20 },
        sortBy: "pct_desc",
      });
    });
    await waitFor(() => expect(screenSpy).toHaveBeenCalledTimes(1));

    act(() => result.current.removeFilterKey("pe_max"));
    await waitFor(() => expect(screenSpy).toHaveBeenCalledTimes(2));
    expect(screenSpy.mock.calls[1]?.[2]?.filters).toEqual({ exclude_st: true });
  });

  it("首屏不预拉 listHookEndpoints，仅打开雷达弹窗时按需拉取，且关闭弹窗时通过 AbortSignal 取消频次预览", async () => {
    const endpointsSpy = vi.spyOn(api, "listHookEndpoints").mockResolvedValue([]);
    vi.spyOn(api, "aiChat").mockResolvedValue(RESP);
    let capturedSignal: AbortSignal | undefined;
    const freqSpy = vi.spyOn(api, "aiPreviewFrequency").mockImplementation((_input, opts) => {
      capturedSignal = opts?.signal;
      return new Promise(() => {});
    });

    const { result } = renderHook(() => useScreenerWorkbench(), { wrapper: createWrapper() });
    await waitFor(() => expect(result.current.meta.data).toBeDefined());
    // 挂载阶段不主动拉取 Hook 端点
    expect(endpointsSpy).not.toHaveBeenCalled();

    // 合并 5 项评分排序选项
    expect(result.current.sortOptions.some((o) => o.value === "score_total_desc")).toBe(true);
    expect(result.current.sortOptions.some((o) => o.value === "score_behavior_desc")).toBe(true);

    act(() => result.current.sendChat("涨幅超过3%"));
    await waitFor(() => expect(result.current.result).not.toBeNull());
    expect(endpointsSpy).not.toHaveBeenCalled();

    // 打开保存策略雷达弹窗后才拉取端点并携带 AbortSignal 预览频次
    act(() => result.current.openSaveRadar());
    await waitFor(() => expect(endpointsSpy).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(freqSpy).toHaveBeenCalledTimes(1));
    expect(capturedSignal).toBeInstanceOf(AbortSignal);
    expect(capturedSignal?.aborted).toBe(false);

    // 关闭弹窗后立即中止未完成的频次预览请求
    act(() => result.current.closeSaveRadar());
    await waitFor(() => expect(capturedSignal?.aborted).toBe(true));
  });
});

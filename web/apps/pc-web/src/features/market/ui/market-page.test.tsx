import type { QuotePush } from "@hq/shared";
import { DEFAULT_WATCHLIST_GROUP_ID, DEFAULT_WATCHLIST_GROUP_NAME, watchlistStore } from "@hq/web-core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App as AntdApp } from "antd";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const { mockQuotes, mockRealtimeState, searchQuotesMock, useQuotesSpy } = vi.hoisted(() => ({
  mockQuotes: {} as Record<string, QuotePush | undefined>,
  mockRealtimeState: { connection: "open", lastRttMs: 42 },
  searchQuotesMock: vi.fn().mockResolvedValue([]),
  useQuotesSpy: vi.fn(),
}));

vi.mock("@/shared/api", () => ({
  api: { searchQuotes: searchQuotesMock },
  realtime: {
    store: (selector: (state: { connection: string; lastRttMs: number | null }) => unknown) =>
      selector(mockRealtimeState),
  },
  useQuoteSubscription: vi.fn(),
  useQuote: (key: string) => mockQuotes[key],
  useQuotes: (keys: readonly string[]) => {
    useQuotesSpy(keys);
    return keys.map((key) => mockQuotes[key]);
  },
}));

import { MarketPage } from "./market-page";

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AntdApp>
        <MemoryRouter>
          <MarketPage />
        </MemoryRouter>
      </AntdApp>
    </QueryClientProvider>,
  );
}

function resetWatchlist(symbols: string[]) {
  watchlistStore.setState({
    groups: [{ id: DEFAULT_WATCHLIST_GROUP_ID, name: DEFAULT_WATCHLIST_GROUP_NAME, symbols }],
    activeGroupId: DEFAULT_WATCHLIST_GROUP_ID,
  });
}

describe("MarketPage 自选分组、防抖搜索与 WS 徽章", () => {
  beforeEach(() => {
    localStorage.clear();
    for (const key of Object.keys(mockQuotes)) delete mockQuotes[key];
    mockRealtimeState.connection = "open";
    mockRealtimeState.lastRttMs = 42;
    searchQuotesMock.mockResolvedValue([]);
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
    Object.defineProperty(window, "ResizeObserver", {
      configurable: true,
      value: class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    });
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("顶部展示 WS 连接状态与 RTT，watchlistStore 外部加自选实时联动", async () => {
    mockQuotes["A_SHARE:600000"] = { symbol: "A_SHARE:600000", last: 10, pct: 1.2, vol: 1000, ts: 1000 };
    resetWatchlist(["A_SHARE:600000"]);
    renderPage();

    expect(screen.getByText("已连接")).toBeTruthy();
    expect(screen.getByText("RTT 42ms")).toBeTruthy();
    expect(screen.getByText("600000")).toBeTruthy();
    expect(useQuotesSpy).toHaveBeenLastCalledWith([]);

    act(() => {
      watchlistStore.getState().addSymbols(DEFAULT_WATCHLIST_GROUP_ID, ["HK:00700"]);
    });
    expect(await screen.findByText("00700")).toBeTruthy();
    expect(screen.getByText("+1.20%")).toBeTruthy();
  });

  it("支持新建/切换/删除自定义分组并持久化", async () => {
    resetWatchlist([]);
    renderPage();

    const input = screen.getByLabelText("新分组名称");
    fireEvent.change(input, { target: { value: "科技" } });
    fireEvent.click(screen.getByRole("button", { name: "新建分组" }));

    await waitFor(() => expect(watchlistStore.getState().groups).toHaveLength(2));
    const created = watchlistStore.getState().groups[1];
    expect(created?.name).toBe("科技");
    expect(watchlistStore.getState().activeGroupId).toBe(created?.id);
    expect(screen.getByText("科技（0）")).toBeTruthy();
    expect(JSON.parse(localStorage.getItem("hq-watchlist") ?? "{}").state.groups[1].name).toBe("科技");

    act(() => {
      if (created) watchlistStore.getState().addSymbols(created.id, ["US:AAPL"]);
    });
    expect(await screen.findByText("AAPL")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "删除分组" }));
    await waitFor(() => expect(watchlistStore.getState().groups).toHaveLength(1));
    expect(watchlistStore.getState().activeGroupId).toBe(DEFAULT_WATCHLIST_GROUP_ID);
  });

  it("勾选后一键批量移除当前分组成员", async () => {
    resetWatchlist(["A_SHARE:600000", "A_SHARE:600001"]);
    renderPage();

    const checkboxes = screen.getAllByRole("checkbox");
    const firstRowCheckbox = checkboxes[1];
    expect(firstRowCheckbox).toBeDefined();
    if (firstRowCheckbox) fireEvent.click(firstRowCheckbox);
    const batchButton = await screen.findByRole("button", { name: /批量移除（1）/ });
    fireEvent.click(batchButton);

    await waitFor(() => {
      expect(watchlistStore.getState().groups[0]?.symbols).toEqual(["A_SHARE:600001"]);
    });
    expect(screen.queryByText("600000")).toBeNull();
    expect(screen.getByText("600001")).toBeTruthy();
  });

  it("按涨跌幅下拉切换前端排序", async () => {
    mockQuotes["A_SHARE:600000"] = { symbol: "A_SHARE:600000", last: 10, pct: 1, vol: 100, ts: 1000 };
    mockQuotes["A_SHARE:600001"] = { symbol: "A_SHARE:600001", last: 10, pct: 3, vol: 100, ts: 1000 };
    resetWatchlist(["A_SHARE:600000", "A_SHARE:600001"]);
    renderPage();

    fireEvent.mouseDown(screen.getByLabelText("自选排序"));
    fireEvent.click(await screen.findByText("涨跌幅由高到低"));

    await waitFor(() => {
      const codes = screen
        .getAllByRole("button")
        .map((el) => el.textContent)
        .filter((text) => text === "600000" || text === "600001");
      expect(codes).toEqual(["600001", "600000"]);
    });
  });

  it("搜索输入防抖后调用 searchQuotes 并支持使用规范化标的键加自选", async () => {
    searchQuotesMock.mockResolvedValue([{ symbol: "600519", name: "贵州茅台", market: "A_SHARE" }]);
    resetWatchlist([]);
    renderPage();

    const input = screen.getByLabelText("搜索标的");
    fireEvent.change(input, { target: { value: "600519" } });
    expect(searchQuotesMock).not.toHaveBeenCalled();

    await waitFor(() => expect(searchQuotesMock).toHaveBeenCalledWith("600519", "A_SHARE", expect.any(Object)));
    expect(await screen.findByText("贵州茅台")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "加自选" }));
    expect(watchlistStore.getState().groups[0]?.symbols).toContain("A_SHARE:600519");
  });
});

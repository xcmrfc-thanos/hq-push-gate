import type { KlineBar } from "@hq/shared";
import {
  DEFAULT_WATCHLIST_GROUP_ID,
  DEFAULT_WATCHLIST_GROUP_NAME,
  WATCHLIST_STORAGE_KEY,
  watchlistStore,
} from "@hq/web-core";
import { QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, queryClient, realtime } from "@/shared/api";
import { KlinePage } from "./kline-page";
import { QuotesPage } from "./quotes-page";

const BARS: KlineBar[] = [
  { t: 1_000, o: 10, h: 11, l: 9.8, c: 10.6, v: 1000 },
  { t: 2_000, o: 10.6, h: 11.2, l: 10.4, c: 10.9, v: 1200 },
];

function LocationProbe() {
  const loc = useLocation();
  return <div data-testid="location">{`${loc.pathname}${loc.search}`}</div>;
}

function renderKline() {
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={["/quotes/kline?symbol=A_SHARE%3A600000"]}>
        <Routes>
          <Route path="/quotes/kline" element={<KlinePage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function resetWatchlist() {
  watchlistStore.setState({
    groups: [{ id: DEFAULT_WATCHLIST_GROUP_ID, name: DEFAULT_WATCHLIST_GROUP_NAME, symbols: [] }],
    activeGroupId: DEFAULT_WATCHLIST_GROUP_ID,
  });
}

function renderQuotes() {
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={["/quotes"]}>
        <Routes>
          <Route path="/quotes" element={<QuotesPage />} />
          <Route path="/quotes/kline" element={<LocationProbe />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  queryClient.clear();
  realtime.reset();
  localStorage.removeItem(WATCHLIST_STORAGE_KEY);
  resetWatchlist();
  vi.spyOn(api, "snapshot").mockResolvedValue([]);
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  realtime.reset();
  resetWatchlist();
  vi.restoreAllMocks();
});

describe("h5 QuotesPage", () => {
  it("点击行情卡片跳转到轻量 K 线页并携带标的", async () => {
    vi.spyOn(api, "kline").mockResolvedValue(BARS);
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/quotes"]}>
          <Routes>
            <Route path="/quotes" element={<QuotesPage />} />
            <Route path="/quotes/kline" element={<LocationProbe />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByText("600000"));
    expect(await screen.findByTestId("location")).toHaveProperty(
      "textContent",
      "/quotes/kline?symbol=A_SHARE%3A600000",
    );
  });

  it("顶部搜索栏防抖调用 searchQuotes 并按结果加入共享自选", async () => {
    const searchSpy = vi
      .spyOn(api, "searchQuotes")
      .mockResolvedValue([{ market: "A_SHARE", symbol: "600519", code: "600519", name: "贵州茅台" }]);
    renderQuotes();

    fireEvent.change(screen.getByPlaceholderText("搜索代码/名称添加自选"), {
      target: { value: "茅台" },
    });
    expect(searchSpy).not.toHaveBeenCalled();
    await waitFor(() => expect(searchSpy).toHaveBeenCalledWith("茅台"));
    expect(await screen.findByText("贵州茅台")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "加自选" }));
    await waitFor(() =>
      expect(watchlistStore.getState().groups.find((g) => g.id === DEFAULT_WATCHLIST_GROUP_ID)?.symbols).toContain(
        "A_SHARE:600519",
      ),
    );
    expect(await screen.findByText("600519")).toBeTruthy();
  });

  it("展示 WS RTT 延迟标签并随连接状态降级", async () => {
    realtime.store.setState({ connection: "open", lastRttMs: 42 });
    const { unmount } = renderQuotes();
    expect((await screen.findByTestId("ws-rtt")).textContent).toBe("WS RTT 42ms");

    unmount();
    queryClient.clear();
    realtime.store.setState({ connection: "closed", lastRttMs: null });
    renderQuotes();
    expect((await screen.findByTestId("ws-rtt")).textContent).toBe("WS 未连接");
  });
});

describe("h5 KlinePage", () => {
  it("首屏加载 1 分钟 K 线并渲染轻量图表", async () => {
    const klineSpy = vi.spyOn(api, "kline").mockResolvedValue(BARS);
    renderKline();
    expect(await screen.findByTestId("kline-chart")).toBeTruthy();
    expect(klineSpy).toHaveBeenCalledWith("A_SHARE", "600000", 1, 120, expect.anything());
    expect(document.querySelector('[data-kline-period="1"]')).toBeTruthy();
    expect(screen.getByText(/1分 · 共 2 根/)).toBeTruthy();
  });

  it("切换周期重新请求对应 period 的 K 线", async () => {
    const klineSpy = vi.spyOn(api, "kline").mockResolvedValue(BARS);
    renderKline();
    await screen.findByTestId("kline-chart");

    fireEvent.click(screen.getByText("5分"));
    await waitFor(() => expect(klineSpy).toHaveBeenCalledWith("A_SHARE", "600000", 5, 120, expect.anything()));
    await waitFor(() => expect(document.querySelector('[data-kline-period="5"]')).toBeTruthy());
  });
});

import { type KlineBar, SCORE_DISCLAIMER, type SymbolScore } from "@hq/shared";
import {
  DEFAULT_WATCHLIST_GROUP_ID,
  DEFAULT_WATCHLIST_GROUP_NAME,
  WATCHLIST_STORAGE_KEY,
  watchlistStore,
} from "@hq/web-core";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, queryClient, realtime } from "@/shared/api";
import { KlinePage } from "./kline-page";
import { QuotesPage } from "./quotes-page";

const BARS: KlineBar[] = [
  { t: 1_000, o: 10, h: 11, l: 9.8, c: 10.6, v: 1000 },
  { t: 2_000, o: 10.6, h: 11.2, l: 10.4, c: 10.9, v: 1200 },
];

const SAMPLE_SCORE: SymbolScore = {
  market: "A_SHARE",
  symbol: "600000",
  name: "浦发银行",
  trade_date: "2026-12-28",
  total_score: 76.5,
  fundamental_score: 82,
  capital_score: 71.2,
  news_score: 64.8,
  behavior_score: 88,
  factors: {
    fundamental: {
      scope: "industry",
      roe: 11.5,
      pe_ttm: 5.2,
      non_st: true,
      sub_scores: { roe: 82.0, pe_ttm: 90.5 },
    },
    capital: {
      net_1d: 1200.5,
      pct_1d: 3.4,
      vol_ratio_5d: 1.4,
      sub_scores: { net_1d: 71.2 },
    },
    news: {
      baseline: 50,
      delta: 14.8,
      positive_count: 2,
      negative_count: 0,
      citations: [{ date: "2026-12-28", title: "业绩预告", category: "positive" }],
    },
    behavior: {
      nature: "neutral_style_profile",
      bars: 120,
      volatility: 18.4,
      avg_amplitude: 2.1,
      sub_scores: { volatility: 88.0 },
    },
  },
  history: [
    {
      trade_date: "2026-12-27",
      total_score: 74,
      fundamental_score: 81,
      capital_score: 69,
      news_score: 62,
      behavior_score: 84,
    },
    {
      trade_date: "2026-12-28",
      total_score: 76.5,
      fundamental_score: 82,
      capital_score: 71.2,
      news_score: 64.8,
      behavior_score: 88,
    },
  ],
  disclaimer: SCORE_DISCLAIMER,
};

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
  vi.spyOn(api, "aiGetSymbolScore").mockRejectedValue(new Error("score not found"));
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
    await waitFor(() => expect(searchSpy).toHaveBeenCalledWith("茅台", undefined, { signal: expect.any(AbortSignal) }));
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

  it("单个标的 Tick 更新仅刷新对应行展示", async () => {
    renderQuotes();
    await screen.findByText("600000");

    act(() => {
      realtime.store.setState((prev) => ({
        quotes: {
          ...prev.quotes,
          "A_SHARE:600000": {
            market: "A_SHARE",
            symbol: "600000",
            last: 10.88,
            pct: 2.35,
            vol: 52000,
            ts: 1_790_000_000_000,
          },
        },
      }));
    });

    expect(await screen.findByText("10.8800")).toBeTruthy();
    expect(screen.getByText("+2.35%")).toBeTruthy();
    // 其余演示标的仍保持初始占位，不被无关 Tick 污染
    expect(screen.getAllByText("等待推送…").length).toBeGreaterThan(0);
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

  it("展示 4 维度客观评分徽章、中性股性标签、免责声明与可展开因子明细", async () => {
    vi.spyOn(api, "kline").mockResolvedValue(BARS);
    const scoreSpy = vi.spyOn(api, "aiGetSymbolScore").mockResolvedValue(SAMPLE_SCORE);
    renderKline();

    expect(await screen.findByTestId("score-badges")).toBeTruthy();
    expect(scoreSpy).toHaveBeenCalledWith("A_SHARE", "600000", 30, { signal: expect.any(AbortSignal) });
    expect(screen.getByText("综合 76.5")).toBeTruthy();
    expect(screen.getByText("基 82")).toBeTruthy();
    expect(screen.getByText("资 71.2")).toBeTruthy();
    expect(screen.getByText("消 64.8")).toBeTruthy();
    expect(screen.getByText("股 88")).toBeTruthy();
    expect(screen.getByText(/历史股性：中性波动\/活跃度画像/)).toBeTruthy();
    expect(screen.getByTestId("score-disclaimer").textContent).toBe(SCORE_DISCLAIMER);

    fireEvent.click(screen.getByRole("button", { name: "展开明细" }));
    const breakdown = await screen.findByTestId("score-factor-breakdown");
    expect(breakdown.textContent).not.toContain("sub_scores");
    expect(breakdown.textContent).not.toContain("{");
    expect(breakdown.textContent).not.toContain("scope:");
    expect(screen.getByText(/历史股性（中性波动\/活跃度画像）/)).toBeTruthy();
    expect(screen.getByText(/ROE: 11.50/)).toBeTruthy();
    expect(screen.getByText(/非ST: 是/)).toBeTruthy();
    expect(screen.getByText(/1日净流入: 1200.50/)).toBeTruthy();
    expect(screen.getByText(/中性基准: 50/)).toBeTruthy();
    expect(screen.getByText(/规则修正: 14.80/)).toBeTruthy();
    expect(screen.getByText(/样本交易日: 120/)).toBeTruthy();
  });

  it("评分接口缺失或异常时优雅展示空态与免责声明", async () => {
    vi.spyOn(api, "kline").mockResolvedValue(BARS);
    vi.spyOn(api, "aiGetSymbolScore").mockRejectedValue(new Error("404 score not found"));
    renderKline();

    expect(await screen.findByTestId("score-empty")).toBeTruthy();
    expect(screen.getByText("暂无该标的客观评分数据")).toBeTruthy();
    expect(screen.getByText(SCORE_DISCLAIMER)).toBeTruthy();
  });
});

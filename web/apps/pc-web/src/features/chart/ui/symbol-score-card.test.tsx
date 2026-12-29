import { SCORE_DISCLAIMER, type SymbolScore } from "@hq/shared";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@/shared/api";
import { BEHAVIOR_NEUTRAL_NOTE } from "../lib/score-factors";
import { SymbolScoreCard } from "./symbol-score-card";

const FORBIDDEN_GUIDANCE_WORDS = [
  ["推", "荐"].join(""),
  ["买", "入"].join(""),
  ["卖", "出"].join(""),
  ["必", "涨"].join(""),
  ["金", "股"].join(""),
];

const SAMPLE_SCORE: SymbolScore = {
  market: "A_SHARE",
  symbol: "600519",
  name: "贵州茅台",
  trade_date: "2026-12-29",
  total_score: 70,
  fundamental_score: 100,
  capital_score: 60,
  news_score: 60,
  behavior_score: 60,
  factors: {
    fundamental: {
      scope: "industry",
      roe: 30.2,
      pe_ttm: 22.5,
      pb: 7.8,
      non_st: true,
      sub_scores: { roe: 96.4, pe_ttm: 72.1, pb: 64.0, non_st: 100 },
    },
    capital: {
      net_1d: 120_000_000,
      vol_ratio_5d: 1.45,
      turnover_rate: 0.65,
      sub_scores: { net_1d: 82.0, vol_ratio_5d: 68.5 },
    },
    news: {
      baseline: 50,
      delta: 10,
      event_count: 2,
      positive_count: 1,
      negative_count: 0,
      neutral_count: 1,
      citations: [{ date: "2026-12-28", title: "年度经营数据客观公告", category: "positive" }],
    },
    behavior: {
      nature: "neutral_style_profile",
      volatility: 1.42,
      max_drawdown: 11.3,
      avg_amplitude: 2.15,
      limit_up_days: 0,
      volume_stability: 0.78,
      sub_scores: { volatility: 75.0, max_drawdown: 62.5 },
    },
  },
  history: [
    {
      trade_date: "2026-12-20",
      total_score: 65,
      fundamental_score: 92,
      capital_score: 56,
      news_score: 55,
      behavior_score: 57,
    },
    {
      trade_date: "2026-12-29",
      total_score: 70,
      fundamental_score: 100,
      capital_score: 60,
      news_score: 60,
      behavior_score: 60,
    },
  ],
};

function renderCard(market = "A_SHARE", symbol = "600519") {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <SymbolScoreCard market={market} symbol={symbol} />
    </QueryClientProvider>,
  );
}

describe("SymbolScoreCard 四维客观画像卡片", () => {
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
    vi.restoreAllMocks();
  });

  it("调用 aiGetSymbolScore(market, symbol, 30) 渲染四维分值、透明因子分位、走势图、中性标注与免责声明且零指导词", async () => {
    const scoreSpy = vi.spyOn(api, "aiGetSymbolScore").mockResolvedValue(SAMPLE_SCORE);
    const { container } = renderCard("A_SHARE", "600519");

    await waitFor(() => expect(scoreSpy).toHaveBeenCalledTimes(1));
    expect(scoreSpy).toHaveBeenCalledWith(
      "A_SHARE",
      "600519",
      30,
      expect.objectContaining({ signal: expect.any(AbortSignal) }),
    );

    expect(await screen.findByText("四维客观画像")).toBeTruthy();
    expect(screen.getByText("70.00")).toBeTruthy();
    expect(screen.getByText(BEHAVIOR_NEUTRAL_NOTE)).toBeTruthy();
    expect(screen.getByText(SCORE_DISCLAIMER)).toBeTruthy();
    expect(screen.getByRole("img", { name: "近30日四维综合参考分走势图" })).toBeTruthy();
    expect(screen.getByText("分位 96.4%")).toBeTruthy();
    expect(screen.getByText("30.20%")).toBeTruthy();

    // 严格零指导性话术合规检查
    const text = container.textContent ?? "";
    for (const word of FORBIDDEN_GUIDANCE_WORDS) {
      expect(text).not.toContain(word);
    }
  });

  it("调节用户自定义权重滑块后即时重算综合参考分并支持恢复等权", async () => {
    vi.spyOn(api, "aiGetSymbolScore").mockResolvedValue(SAMPLE_SCORE);
    renderCard("A_SHARE", "600519");

    expect(await screen.findByText("70.00")).toBeTruthy();

    // 通过键盘右箭头提高基本面权重（25 -> 50），综合参考分由 70.00 上升至 76.00
    const fundamentalSlider = screen.getByRole("slider", { name: "基本面权重" });
    for (let i = 0; i < 5; i++) {
      fireEvent.keyDown(fundamentalSlider, { key: "ArrowRight", code: "ArrowRight", keyCode: 39, which: 39 });
    }

    // 基本面权重变为 50，其余 25/25/25，总权 125：(100*50 + 60*25 + 60*25 + 60*25) / 125 = 76.00
    await waitFor(() => expect(screen.getByText("76.00")).toBeTruthy());

    fireEvent.click(screen.getByRole("button", { name: "恢复等权" }));
    await waitFor(() => expect(screen.getByText("70.00")).toBeTruthy());
  });
});

import { type AIMeta, type AIQueryResp, SCORE_DISCLAIMER } from "@hq/shared";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ScreenerPage } from "./screener-page";

const META: AIMeta = {
  condition_version: 2,
  groups: { max_depth: 2, max_items: 10 },
  sort_options: [
    { value: "pct_desc", label: "涨幅↓" },
    { value: "amount_desc", label: "成交额↓" },
  ],
  filter_options: {
    boards: [
      { value: "MAIN", label: "主板" },
      { value: "CHINEXT", label: "创业板" },
    ],
  },
  query_types: [
    { type: "MA_BULL", label: "均线多头", rule_type: "", scope: "daily", fields: [] },
    { type: "ABOVE_MA", label: "站上均线", rule_type: "", scope: "daily", fields: [] },
    {
      type: "PCT_CHANGE",
      label: "涨跌幅",
      rule_type: "PCT_CHANGE",
      fields: [
        { name: "threshold", label: "阈值", type: "float" },
        { name: "direction", label: "方向", type: "enum", values: ["up", "down"] },
      ],
    },
  ],
};

const DAILY_RESP: AIQueryResp = {
  condition: { type: "MA_BULL" },
  filters: { exclude_st: true, boards: ["MAIN"] },
  changes: "已叠加均线多头与主板过滤",
  symbols: [
    {
      symbol: "600000",
      name: "浦发银行",
      last: 10.2,
      pct: 1.5,
      volume: 100000,
      amount: 1.02e8,
      pe_ttm: 5.24,
      market_cap: 3.2e11,
      main_net_inflow: 1.2e8,
      rsi14: 56.74,
      consec_up_days: 3,
      hit_reason: "MA5>MA10",
    },
  ],
  summary: {
    total: 1,
    avg_pct: 1.5,
    up_count: 1,
    down_count: 0,
    total_amount: 1.02e8,
    top_gainer: { symbol: "600000", name: "浦发银行", pct: 1.5 },
    top_industries: [],
    highlights: ["均线多头 1 只"],
    disclaimer: "客观盘面汇总，不构成投资建议",
  },
  sort_by: "pct_desc",
  market: "A_SHARE",
  condition_version: 2,
};

const PREVIEW = {
  days: 30,
  avg_daily: 12.5,
  max_daily: 20,
  min_daily: 3,
  recent: [{ date: "2026-01-02", hits: 12 }],
};

const mocks = vi.hoisted(() => ({
  aiMeta: vi.fn(),
  aiChat: vi.fn(),
  aiScreen: vi.fn(),
  aiPreviewFrequency: vi.fn(),
  aiGetSymbolScore: vi.fn(),
  createRadar: vi.fn(async (input: unknown) => input),
  createRule: vi.fn(async (input: unknown) => input),
}));

vi.mock("@/shared/ui/toast", () => ({
  toast: { info: vi.fn(), success: vi.fn(), error: vi.fn() },
}));

vi.mock("@/shared/api", () => ({
  api: {
    aiMeta: (...args: unknown[]) => mocks.aiMeta(...args),
    aiChat: (...args: unknown[]) => mocks.aiChat(...args),
    aiScreen: (...args: unknown[]) => mocks.aiScreen(...args),
    aiPreviewFrequency: (...args: unknown[]) => mocks.aiPreviewFrequency(...args),
    aiGetSymbolScore: (...args: unknown[]) => mocks.aiGetSymbolScore(...args),
    createRadar: (input: unknown) => mocks.createRadar(input),
    createRule: (input: unknown) => mocks.createRule(input),
  },
}));

function renderScreener() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ScreenerPage />
    </QueryClientProvider>,
  );
}

describe("H5 ScreenerPage AI 多轮选股与策略雷达", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("走 api.aiChat 展示盘面总结/筛选器，日频结果禁用订阅并可保存为策略雷达", async () => {
    mocks.aiMeta.mockResolvedValue(META);
    mocks.aiChat.mockResolvedValue(DAILY_RESP);
    mocks.aiPreviewFrequency.mockResolvedValue(PREVIEW);

    const { container } = renderScreener();
    await screen.findByText("积木条件（可选微调）");

    const input = container.querySelector('input[placeholder^="AI 选股"]') as HTMLInputElement;
    fireEvent.change(input, { target: { value: "均线多头" } });
    fireEvent.click(screen.getByRole("button", { name: "AI 选股" }));

    await screen.findByText("盘面客观汇总");
    expect(mocks.aiChat).toHaveBeenCalledWith({
      q: "均线多头",
      prev_condition: null,
      prev_filters: undefined,
      prev_sort_by: "pct_desc",
      prev_summary: undefined,
      market: "A_SHARE",
      limit: 20,
    });
    expect(screen.getByText("客观盘面汇总，不构成投资建议")).toBeTruthy();
    expect(screen.getByText(/均线多头 1 只/)).toBeTruthy();
    expect(screen.getByText("PE 5.2")).toBeTruthy();
    expect(screen.getByText("市值 3200.00亿元")).toBeTruthy();
    expect(screen.getByText("主力净流入 +1.20亿元")).toBeTruthy();
    expect(screen.getByText("RSI14 56.7")).toBeTruthy();
    expect(screen.getByText("连涨 3 天")).toBeTruthy();
    expect(screen.getAllByText("含日频指标，仅支持策略雷达").length).toBeGreaterThan(0);
    expect(screen.queryByRole("button", { name: "订阅" })).toBeNull();
    expect(screen.getByText("仅雷达")).toBeTruthy();

    // 多轮追问：携带上一轮条件/筛选/排序 + 结构化白名单 prev_summary
    mocks.aiChat.mockResolvedValueOnce({ ...DAILY_RESP, changes: "已按成交额排序", sort_by: "amount_desc" });
    fireEvent.change(input, { target: { value: "按成交额排序" } });
    fireEvent.click(screen.getByRole("button", { name: "追问" }));
    await waitFor(() =>
      expect(mocks.aiChat).toHaveBeenLastCalledWith({
        q: "按成交额排序",
        prev_condition: { type: "MA_BULL" },
        prev_filters: { exclude_st: true, boards: ["MAIN"] },
        prev_sort_by: "pct_desc",
        prev_summary: {
          total: 1,
          avg_pct: 1.5,
          top_industries: [],
          symbols: [{ symbol: "600000", name: "浦发银行", pct: 1.5, last: 10.2, amount: 1.02e8 }],
        },
        market: "A_SHARE",
        limit: 20,
      }),
    );

    // 保存为策略雷达弹窗 → 近 30 天频次预览 + 选择企业微信通道 + api.createRadar
    fireEvent.click(screen.getByRole("button", { name: "保存为策略雷达" }));
    await waitFor(() =>
      expect(mocks.aiPreviewFrequency).toHaveBeenCalledWith({
        condition: { type: "MA_BULL" },
        filters: { exclude_st: true, boards: ["MAIN"] },
        market: "A_SHARE",
        days: 30,
      }),
    );
    expect(await screen.findByText(/近 30 天日均命中/)).toBeTruthy();
    expect(screen.getByText("12.5")).toBeTruthy();
    fireEvent.click(screen.getByRole("option", { name: "企业微信" }));
    const saveButtons = await screen.findAllByRole("button", { name: "保存" });
    fireEvent.click(saveButtons[saveButtons.length - 1] as HTMLButtonElement);
    await waitFor(() =>
      expect(mocks.createRadar).toHaveBeenCalledWith({
        name: "均线多头排列",
        market: "A_SHARE",
        condition: { type: "MA_BULL" },
        filters: { exclude_st: true, boards: ["MAIN"] },
        sortBy: "amount_desc",
        intervalSec: 60,
        channelPrefer: "wecom",
        tradingHoursOnly: true,
      }),
    );
  });

  it("顶部精选策略模板一键选股并支持撤回上一轮", async () => {
    mocks.aiMeta.mockResolvedValue(META);
    mocks.aiChat.mockResolvedValue(DAILY_RESP);
    mocks.aiPreviewFrequency.mockResolvedValue(PREVIEW);
    mocks.aiScreen.mockResolvedValue({
      ...DAILY_RESP,
      condition: { type: "ABOVE_MA", period: 20 },
      filters: { pe_max: 20, roe_min: 15, exclude_st: true },
      sort_by: "roe_desc",
    });

    const { container } = renderScreener();
    await screen.findByText("积木条件（可选微调）");
    expect(screen.getByText("趋势多头放量")).toBeTruthy();
    expect(screen.getByText("涨停强势股")).toBeTruthy();

    const input = container.querySelector('input[placeholder^="AI 选股"]') as HTMLInputElement;
    fireEvent.change(input, { target: { value: "均线多头" } });
    fireEvent.click(screen.getByRole("button", { name: "AI 选股" }));
    await screen.findByText(/条件：均线多头排列/);

    fireEvent.click(screen.getByText("低估值高 ROE 蓝筹"));
    await waitFor(() =>
      expect(mocks.aiScreen).toHaveBeenCalledWith({ type: "ABOVE_MA", period: 20 }, 20, {
        market: "A_SHARE",
        sortBy: "roe_desc",
        filters: { pe_max: 20, roe_min: 15, exclude_st: true },
      }),
    );
    await screen.findByText(/条件：站上 20 日均线/);

    fireEvent.click(screen.getByRole("button", { name: "撤回上一轮" }));
    await waitFor(() => expect(screen.getByText(/条件：均线多头排列/)).toBeTruthy());
    expect(screen.getByText("PE 5.2")).toBeTruthy();
    expect(mocks.aiChat).toHaveBeenCalledTimes(1);
  });

  it("市场切换为港股后按当前条件重新选股", async () => {
    mocks.aiMeta.mockResolvedValue(META);
    mocks.aiChat.mockResolvedValue(DAILY_RESP);
    mocks.aiScreen.mockResolvedValue({ ...DAILY_RESP, market: "HK" });

    const { container } = renderScreener();
    await screen.findByText("积木条件（可选微调）");
    const input = container.querySelector('input[placeholder^="AI 选股"]') as HTMLInputElement;
    fireEvent.change(input, { target: { value: "均线多头" } });
    fireEvent.click(screen.getByRole("button", { name: "AI 选股" }));
    await screen.findByText("盘面客观汇总");

    fireEvent.click(screen.getByRole("option", { name: "港股" }));
    await waitFor(() =>
      expect(mocks.aiScreen).toHaveBeenCalledWith({ type: "MA_BULL" }, 20, {
        market: "HK",
        sortBy: "pct_desc",
        filters: { exclude_st: true, boards: ["MAIN"] },
      }),
    );
  });

  it("结果卡片展示 4 维度客观评分徽章、免责声明并支持按需展开因子明细", async () => {
    mocks.aiMeta.mockResolvedValue(META);
    mocks.aiChat.mockResolvedValue({
      ...DAILY_RESP,
      symbols: [
        {
          ...DAILY_RESP.symbols[0],
          symbol: "600000",
          last: 10.2,
          pct: 1.5,
          volume: 100000,
          score_total: 78.5,
          score_fundamental: 80,
          score_capital: 72,
          score_news: 66,
          score_behavior: 96,
        },
      ],
    });
    mocks.aiGetSymbolScore.mockResolvedValue({
      market: "A_SHARE",
      symbol: "600000",
      trade_date: "2026-12-28",
      total_score: 78.5,
      fundamental_score: 80,
      capital_score: 72,
      news_score: 66,
      behavior_score: 96,
      factors: {
        fundamental: {
          scope: "market",
          roe: 12.1,
          non_st: true,
          sub_scores: { roe: 80 },
        },
        capital: {
          net_1d: 500,
          sub_scores: { net_1d: 72 },
        },
        news: { baseline: 50, delta: 16 },
        behavior: {
          nature: "neutral_style_profile",
          bars: 120,
          volatility: 19.2,
          sub_scores: { volatility: 96 },
        },
      },
      disclaimer: SCORE_DISCLAIMER,
    });

    const { container } = renderScreener();
    await screen.findByText("积木条件（可选微调）");
    const input = container.querySelector('input[placeholder^="AI 选股"]') as HTMLInputElement;
    fireEvent.change(input, { target: { value: "均线多头" } });
    fireEvent.click(screen.getByRole("button", { name: "AI 选股" }));

    expect(await screen.findByTestId("score-badges")).toBeTruthy();
    expect(screen.getByText("综合 78.5")).toBeTruthy();
    expect(screen.getByText("基 80")).toBeTruthy();
    expect(screen.getByText("资 72")).toBeTruthy();
    expect(screen.getByText("消 66")).toBeTruthy();
    expect(screen.getByText("股 96")).toBeTruthy();
    expect(screen.getByTestId("screener-score-disclaimer").textContent).toBe(SCORE_DISCLAIMER);

    fireEvent.click(screen.getByRole("button", { name: "因子明细" }));
    const breakdown = await screen.findByTestId("score-factor-breakdown");
    expect(breakdown.textContent).not.toContain("sub_scores");
    expect(breakdown.textContent).not.toContain("{");
    expect(breakdown.textContent).not.toContain("scope:");
    expect(mocks.aiGetSymbolScore).toHaveBeenCalledWith("A_SHARE", "600000", 30, { signal: expect.any(AbortSignal) });
    expect(screen.getByText(/历史股性（中性波动\/活跃度画像）/)).toBeTruthy();
    expect(screen.getByText(/ROE: 12.10/)).toBeTruthy();
    expect(screen.getByText(/非ST: 是/)).toBeTruthy();
    expect(screen.getByText(/1日净流入: 500/)).toBeTruthy();
    expect(screen.getByText(/中性基准: 50/)).toBeTruthy();
    expect(screen.getByText(/规则修正: 16/)).toBeTruthy();
    expect(screen.getByText(/样本交易日: 120/)).toBeTruthy();
  });
});

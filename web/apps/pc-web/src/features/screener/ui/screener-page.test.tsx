import {
  type AIChatPrevSummary,
  type AIMeta,
  type AIQueryResp,
  type AIScreenSymbol,
  SCORE_DISCLAIMER,
} from "@hq/shared";
import { watchlistStore } from "@hq/web-core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App as AntdApp } from "antd";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@/shared/api";
import { ScreenerPage } from "./screener-page";

const META: AIMeta = {
  condition_version: 2,
  groups: { max_depth: 2, max_items: 10 },
  filter_options: { boards: [{ value: "MAIN", label: "主板" }] },
  sort_options: [
    { value: "pct_desc", label: "涨幅由高到低" },
    { value: "amount_desc", label: "成交额由高到低" },
    { value: "roe_desc", label: "ROE 由高到低" },
  ],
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
    {
      type: "ABOVE_MA",
      label: "站上均线",
      rule_type: "DAILY",
      fields: [{ name: "period", label: "周期", type: "enum", values: ["5", "10", "20", "60"] }],
    },
  ],
};

const ROW: AIScreenSymbol = {
  symbol: "600519",
  name: "贵州茅台",
  board: "MAIN",
  last: 1688,
  pct: 3.25,
  volume: 100000,
  amount: 168800000,
  pe_ttm: 18.5,
  roe: 28.4,
  hit_reason: "涨幅 ≥ 3%",
};

const BASE_SUMMARY = {
  total: 2,
  avg_pct: 2.1,
  up_count: 2,
  down_count: 0,
  total_amount: 168800000,
  top_gainer: { symbol: "600519", name: "贵州茅台", pct: 3.25 },
  top_industries: [{ name: "白酒", count: 1 }],
  highlights: ["白酒板块领涨"],
  disclaimer: "仅为客观统计，不构成投资建议",
};

function makeResult(overrides: Partial<AIQueryResp> = {}): AIQueryResp {
  return {
    condition: { type: "PCT_CHANGE", threshold: 3, direction: "up" },
    filters: { exclude_st: true, pe_max: 20, roe_min: 15 },
    sort_by: "pct_desc",
    market: "A_SHARE",
    symbols: [ROW],
    summary: BASE_SUMMARY,
    condition_version: 2,
    ...overrides,
  };
}

function renderPage() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <AntdApp>
        <MemoryRouter initialEntries={["/ai"]}>
          <ScreenerPage />
        </MemoryRouter>
      </AntdApp>
    </QueryClientProvider>,
  );
}

describe("ScreenerPage 选股工作台", () => {
  beforeEach(() => {
    localStorage.clear();
    watchlistStore.setState({
      groups: [{ id: "default", name: "默认分组", symbols: [] }],
      activeGroupId: "default",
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
    Object.defineProperty(window, "ResizeObserver", {
      configurable: true,
      value: class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    });
    vi.spyOn(api, "aiMeta").mockResolvedValue(META);
    vi.spyOn(api, "listHookEndpoints").mockResolvedValue([]);
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("多轮气泡携带 prev_summary、撤回上一轮回退状态，并展示动态列与雷达频次预警", async () => {
    const first = makeResult();
    const second = makeResult({
      filters: { exclude_st: true, boards: ["MAIN"] },
      sort_by: "amount_desc",
      summary: { ...BASE_SUMMARY, total: 5, avg_pct: 4.2 },
    });
    const chatSpy = vi.spyOn(api, "aiChat").mockResolvedValueOnce(first).mockResolvedValueOnce(second);
    const freqSpy = vi.spyOn(api, "aiPreviewFrequency").mockResolvedValue({
      days: 30,
      avg_daily: 45.2,
      max_daily: 70,
      min_daily: 12,
      recent: [{ date: "2026-12-01", hits: 45 }],
    });

    const { container } = renderPage();
    const input = screen.getByPlaceholderText(/AI 选股 \/ 问答/);
    fireEvent.change(input, { target: { value: "涨幅超过3%且低估值高ROE" } });
    fireEvent.click(screen.getByRole("button", { name: "AI 选股" }));

    await waitFor(() => expect(chatSpy).toHaveBeenCalledTimes(1));
    expect(chatSpy.mock.calls[0]?.[0]).toMatchObject({
      q: "涨幅超过3%且低估值高ROE",
      limit: 50,
      market: "A_SHARE",
    });
    expect(chatSpy.mock.calls[0]?.[0].prev_summary).toBeUndefined();

    await waitFor(() => expect(screen.getAllByText("PE(TTM)").length).toBeGreaterThan(0));
    expect(screen.getAllByText("ROE").length).toBeGreaterThan(0);
    expect(screen.getAllByText(/排除 ST/).length).toBeGreaterThan(0);
    expect(screen.getAllByText("贵州茅台").length).toBeGreaterThan(0);

    const nextInput = screen.getByPlaceholderText(/多轮追问/);
    fireEvent.change(nextInput, { target: { value: "仅看主板" } });
    fireEvent.click(screen.getByRole("button", { name: /追问调整/ }));

    await waitFor(() => expect(chatSpy).toHaveBeenCalledTimes(2));
    const prevSummary = chatSpy.mock.calls[1]?.[0].prev_summary as AIChatPrevSummary;
    expect(typeof prevSummary).toBe("object");
    expect(prevSummary).toMatchObject({
      total: 2,
      avg_pct: 2.1,
      top_industries: [{ name: "白酒", count: 1 }],
    });
    expect(prevSummary.symbols).toHaveLength(1);
    expect(prevSummary.symbols?.[0]).toMatchObject({
      symbol: "600519",
      name: "贵州茅台",
      board: "MAIN",
      pct: 3.25,
    });
    await waitFor(() => expect(screen.getAllByText(/板块：主板/).length).toBeGreaterThan(0));
    expect((screen.getByPlaceholderText(/多轮追问/) as HTMLInputElement).value).toBe("");

    fireEvent.click(screen.getByRole("button", { name: "撤回上一轮" }));
    await waitFor(() => expect(screen.queryAllByText(/板块：主板/)).toHaveLength(0));
    expect(screen.getAllByText(/ROE ≥ 15%/).length).toBeGreaterThan(0);
    expect(container.querySelectorAll(".chat-bubble")).toHaveLength(2);

    fireEvent.click(screen.getByRole("button", { name: "保存为策略雷达" }));
    await waitFor(() => expect(freqSpy).toHaveBeenCalledTimes(1));
    expect(freqSpy.mock.calls[0]?.[0]).toMatchObject({
      condition: first.condition,
      filters: first.filters,
      market: "A_SHARE",
      days: 30,
    });
    await waitFor(() => expect(screen.getAllByText(/命中过频/).length).toBeGreaterThan(0));
    expect(screen.getAllByText(/收紧阈值/).length).toBeGreaterThan(0);

    const rowEl = screen.getByText("600519").closest("tr");
    const checkbox = rowEl?.querySelector("input[type='checkbox']") as HTMLInputElement | null;
    expect(checkbox).not.toBeNull();
    fireEvent.click(checkbox as HTMLInputElement);
    await waitFor(() =>
      expect((screen.getByRole("button", { name: /批量加自选/ }) as HTMLButtonElement).disabled).toBe(false),
    );
    fireEvent.click(screen.getByRole("button", { name: /批量加自选/ }));
    expect(watchlistStore.getState().groups[0]?.symbols).toContain("A_SHARE:600519");
  }, 20_000);

  it("套用模板一键选股，筛选栏回显并双向同步后立即选股", async () => {
    const screenSpy = vi
      .spyOn(api, "aiScreen")
      .mockResolvedValue(makeResult({ condition: { type: "ABOVE_MA", period: 20 } }));

    renderPage();
    await screen.findByText("+ 添加条件");
    fireEvent.click(screen.getByRole("button", { name: "套用模板 低估值高 ROE 蓝筹" }));
    await waitFor(() => expect(screenSpy).toHaveBeenCalledTimes(1));
    expect(screenSpy.mock.calls[0]).toEqual([
      { type: "ABOVE_MA", period: 20 },
      50,
      {
        market: "A_SHARE",
        sortBy: "roe_desc",
        filters: { pe_max: 20, roe_min: 15, exclude_st: true },
      },
    ]);

    expect((screen.getByLabelText("PE 上限") as HTMLInputElement).value).toBe("20");
    expect(
      (screen.getByRole("switch", { name: "排除 ST / *ST" }) as HTMLButtonElement).getAttribute("aria-checked"),
    ).toBe("true");

    fireEvent.click(screen.getByLabelText("主板"));
    fireEvent.click(screen.getByRole("button", { name: /立即选股/ }));
    await waitFor(() => expect(screenSpy).toHaveBeenCalledTimes(2));
    expect(screenSpy.mock.calls[1]?.[2]?.filters).toEqual({
      pe_max: 20,
      roe_min: 15,
      exclude_st: true,
      boards: ["MAIN"],
    });
  }, 20_000);

  it("展示四维客观评分、支持权重滑块即时客户端重排、透明因子浮层与免责声明且零指导词", async () => {
    const scoreRows: AIScreenSymbol[] = [
      {
        ...ROW,
        symbol: "600519",
        name: "贵州茅台",
        score_total: 70,
        score_fundamental: 96,
        score_capital: 52,
        score_news: 60,
        score_behavior: 72,
      },
      {
        ...ROW,
        symbol: "300750",
        name: "宁德时代",
        score_total: 74,
        score_fundamental: 50,
        score_capital: 98,
        score_news: 70,
        score_behavior: 78,
      },
    ];
    vi.spyOn(api, "aiChat").mockResolvedValue(makeResult({ symbols: scoreRows }));

    const { container } = renderPage();
    fireEvent.change(screen.getByPlaceholderText(/AI 选股 \/ 问答/), { target: { value: "涨幅超过3%" } });
    fireEvent.click(screen.getByRole("button", { name: "AI 选股" }));

    await waitFor(() => expect(screen.getAllByText("综合参考分").length).toBeGreaterThan(0));
    expect(screen.getByText(SCORE_DISCLAIMER)).toBeTruthy();

    // 默认等权保持服务端原序（600519 在前，300750 在后）
    const rowKeysBefore = Array.from(container.querySelectorAll("tbody tr[data-row-key]")).map((tr) =>
      tr.getAttribute("data-row-key"),
    );
    expect(rowKeysBefore).toEqual(["600519", "300750"]);

    // 调高资金面权重滑块 -> 300750（资金面 98）即时重排至第一行
    const capitalSlider = screen.getByRole("slider", { name: "资金面权重" });
    for (let i = 0; i < 10; i++) {
      fireEvent.keyDown(capitalSlider, { key: "ArrowRight", code: "ArrowRight", keyCode: 39, which: 39 });
    }

    await waitFor(() => {
      const rowKeysAfter = Array.from(container.querySelectorAll("tbody tr[data-row-key]")).map((tr) =>
        tr.getAttribute("data-row-key"),
      );
      expect(rowKeysAfter).toEqual(["300750", "600519"]);
    });

    // 打开透明因子浮层
    fireEvent.click(screen.getByRole("button", { name: "300750四维因子明细" }));
    expect(await screen.findByText("透明原始统计因子")).toBeTruthy();

    // 严格零指导词检查
    const forbidden = [
      ["推", "荐"].join(""),
      ["买", "入"].join(""),
      ["卖", "出"].join(""),
      ["必", "涨"].join(""),
      ["金", "股"].join(""),
    ];
    const fullText = container.textContent ?? "";
    for (const word of forbidden) {
      expect(fullText).not.toContain(word);
    }
  }, 20_000);
});

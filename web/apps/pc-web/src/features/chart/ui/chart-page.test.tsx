import type { AlertRule, KlineBar } from "@hq/shared";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App as AntdApp } from "antd";
import type { KLineData } from "klinecharts";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@/shared/api";
import { dispatchKlineFrame } from "../model/use-kline-stream";
import { ChartPage } from "./chart-page";

const { chartMock, initMock, disposeMock } = vi.hoisted(() => {
  const chartMock = {
    setDataLoader: vi.fn(),
    setStyles: vi.fn(),
    setPeriod: vi.fn(),
    setSymbol: vi.fn(),
    resetData: vi.fn(),
    removeIndicator: vi.fn(),
    createIndicator: vi.fn(),
    removeOverlay: vi.fn(),
    createOverlay: vi.fn(),
    convertFromPixel: vi.fn(),
  };
  return { chartMock, initMock: vi.fn(() => chartMock), disposeMock: vi.fn() };
});

vi.mock("klinecharts", () => ({ init: initMock, dispose: disposeMock }));

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AntdApp>
        <MemoryRouter initialEntries={["/chart?symbol=A_SHARE:600000"]}>
          <ChartPage />
        </MemoryRouter>
      </AntdApp>
    </QueryClientProvider>,
  );
}

const bars: KlineBar[] = [{ t: 1_700_000_040_000, o: 10, h: 10.5, l: 9.8, c: 10.25, v: 1000 }];

describe("ChartPage 叠加指标、预警横线、防拖拽误触与 onKline 闭合帧", () => {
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
    vi.spyOn(api, "listRules").mockResolvedValue([
      {
        id: "r-above",
        market: "A_SHARE",
        symbol: "600000",
        ruleType: "PRICE_ABOVE",
        condition: '{"threshold":12.5}',
        cooldownSec: 60,
        status: 1,
      },
      {
        id: "r-below",
        market: "A_SHARE",
        symbol: "600000",
        ruleType: "PRICE_BELOW",
        condition: '{"threshold":11.2}',
        cooldownSec: 60,
        status: 1,
      },
    ]);
    vi.spyOn(api, "kline").mockResolvedValue(bars);
    vi.spyOn(api, "snapshot").mockResolvedValue([]);
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    for (const fn of Object.values(chartMock)) fn.mockReset();
    initMock.mockImplementation(() => chartMock);
    disposeMock.mockReset();
  });

  it("默认叠加 MA5/10/20/60 主图均线与成交量副图，切换副图为 MACD", async () => {
    renderPage();
    await waitFor(() =>
      expect(chartMock.createIndicator).toHaveBeenCalledWith(
        { name: "MA", paneId: "candle_pane", calcParams: [5, 10, 20, 60] },
        false,
      ),
    );
    expect(chartMock.createIndicator).toHaveBeenCalledWith({ name: "VOL" }, false);

    fireEvent.click(screen.getByText("MACD"));
    await waitFor(() => expect(chartMock.createIndicator).toHaveBeenCalledWith({ name: "MACD" }, false));
    expect(chartMock.removeIndicator).toHaveBeenCalledWith({ name: "MACD" });
  });

  it("拉取活跃价格预警并在图表绘制标注方向的水平参考线，图例同步展示", async () => {
    renderPage();
    await waitFor(() =>
      expect(chartMock.createOverlay).toHaveBeenCalledWith(
        expect.objectContaining({
          name: "simpleTag",
          points: [{ value: 12.5 }],
          extendData: "高于 12.5",
        }),
      ),
    );
    expect(chartMock.createOverlay).toHaveBeenCalledWith(
      expect.objectContaining({ points: [{ value: 11.2 }], extendData: "低于 11.2" }),
    );
    expect(chartMock.removeOverlay).toHaveBeenCalledWith({ groupId: "alert-price-lines" });
    expect(await screen.findByText("高于 12.5")).toBeTruthy();
    expect(screen.getByText("低于 11.2")).toBeTruthy();
  });

  it("按当前价与按价格线快捷建预警，且拖拽平移不误触点图取价", async () => {
    const createSpy = vi.spyOn(api, "createRule").mockImplementation(async (rule: AlertRule) => rule);
    renderPage();

    const currentBtn = screen.getByRole("button", { name: "按当前价建预警" });
    await waitFor(() => expect((currentBtn as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(currentBtn);
    await waitFor(() =>
      expect(createSpy).toHaveBeenCalledWith({
        market: "A_SHARE",
        symbol: "600000",
        ruleType: "PRICE_ABOVE",
        condition: '{"threshold":10.25}',
        cooldownSec: 60,
        status: 1,
      }),
    );

    // 拖拽平移（位移 > 5px）不触发取价
    const chartBox = screen.getByTitle("点击图表可取价格线");
    chartMock.convertFromPixel.mockReturnValue([{ value: 8.88 }]);
    fireEvent.mouseDown(chartBox, { clientX: 100, clientY: 100 });
    fireEvent.click(chartBox, { clientX: 140, clientY: 100 });
    const priceInput = screen.getByLabelText("价格线价格") as HTMLInputElement;
    expect(priceInput.value).toBe("");

    // 原地点击触发取价并提交
    fireEvent.click(screen.getByText("价格低于"));
    chartMock.convertFromPixel.mockReturnValue([{ value: 9.876 }]);
    fireEvent.mouseDown(chartBox, { clientX: 100, clientY: 100 });
    fireEvent.click(chartBox, { clientX: 101, clientY: 101 });
    await waitFor(() => expect(priceInput.value).toBe("9.88"));
    fireEvent.click(screen.getByRole("button", { name: "按价格线建预警" }));
    await waitFor(() =>
      expect(createSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          ruleType: "PRICE_BELOW",
          condition: '{"threshold":9.88}',
          status: 1,
        }),
      ),
    );
  });

  it("接收匹配标的与周期的 onKline 闭合帧并增量推送至图表，忽略其它周期/标的", async () => {
    const barCallback = vi.fn<(bar: KLineData) => void>();
    chartMock.setDataLoader.mockImplementation(
      (loader: { subscribeBar?: (opts: { callback: (bar: KLineData) => void }) => void }) => {
        loader.subscribeBar?.({ callback: barCallback });
      },
    );

    renderPage();
    await waitFor(() => expect(chartMock.setDataLoader).toHaveBeenCalled());

    act(() => {
      // 不匹配的周期（5m）与不匹配的标的应被过滤
      dispatchKlineFrame({
        symbol: "A_SHARE:600000",
        period: 5,
        begin_ts: 1_700_000_100_000,
        open: 10,
        high: 11,
        low: 9,
        close: 10.5,
        volume: 500,
        amount: 5250,
      });
      dispatchKlineFrame({
        symbol: "A_SHARE:600519",
        period: 1,
        begin_ts: 1_700_000_100_000,
        open: 1600,
        high: 1610,
        low: 1590,
        close: 1605,
        volume: 500,
        amount: 800000,
      });
    });
    expect(barCallback).not.toHaveBeenCalled();

    act(() => {
      dispatchKlineFrame({
        symbol: "A_SHARE:600000",
        period: 1,
        begin_ts: 1_700_000_100_000,
        open: 10.25,
        high: 10.9,
        low: 10.2,
        close: 10.8,
        volume: 2200,
        amount: 23500,
      });
    });

    expect(barCallback).toHaveBeenCalledWith({
      timestamp: 1_700_000_100_000,
      open: 10.25,
      high: 10.9,
      low: 10.2,
      close: 10.8,
      volume: 2200,
      turnover: 23500,
    });
  });
});

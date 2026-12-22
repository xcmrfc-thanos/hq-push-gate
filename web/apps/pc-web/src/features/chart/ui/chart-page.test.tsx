import type { AlertRule, KlineBar } from "@hq/shared";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App as AntdApp } from "antd";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@/shared/api";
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

describe("ChartPage 叠加指标、预警横线与快捷建预警", () => {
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

  it("按当前价与按价格线快捷建预警均直接调用 api.createRule（方向与阈值正确）", async () => {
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

    fireEvent.click(screen.getByText("价格低于"));
    chartMock.convertFromPixel.mockReturnValue([{ value: 9.876 }]);
    fireEvent.click(screen.getByTitle("点击图表可取价格线"));
    const priceInput = screen.getByLabelText("价格线价格");
    await waitFor(() => expect((priceInput as HTMLInputElement).value).toBe("9.88"));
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
});

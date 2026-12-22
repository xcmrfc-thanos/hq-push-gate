import type { KlineBar } from "@hq/shared";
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

beforeEach(() => {
  queryClient.clear();
  realtime.reset();
  vi.spyOn(api, "snapshot").mockResolvedValue([]);
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  realtime.reset();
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

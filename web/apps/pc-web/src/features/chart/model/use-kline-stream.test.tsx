import type { KlinePush } from "@hq/api-client";
import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { realtime } from "@/shared/api";
import type { ChartPeriodKey } from "../lib/periods";
import { useKlineStream } from "./use-kline-stream";

describe("useKlineStream", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("复用单例 realtime.subscribeKline 订阅与退订，不新建第二条 WebSocket", () => {
    const wsSpy = vi.spyOn(globalThis, "WebSocket");
    const unsub = vi.fn();
    const captured: { handler: ((frame: KlinePush) => void) | null } = { handler: null };
    const subSpy = vi.spyOn(realtime, "subscribeKline").mockImplementation((_sym, _period, handler) => {
      captured.handler = handler;
      return unsub;
    });
    const onKline = vi.fn();

    const { rerender, unmount } = renderHook(
      ({ sym, periodKey, minutes }: { sym: string; periodKey: ChartPeriodKey; minutes: number }) =>
        useKlineStream(sym, periodKey, minutes, onKline),
      { initialProps: { sym: "A_SHARE:600000", periodKey: "1m" as ChartPeriodKey, minutes: 1 } },
    );

    expect(wsSpy).not.toHaveBeenCalled();
    expect(subSpy).toHaveBeenCalledTimes(1);
    expect(subSpy).toHaveBeenCalledWith("A_SHARE:600000", "1m", expect.any(Function));

    // 过滤不匹配的标的或周期
    captured.handler?.({
      symbol: "A_SHARE:600000",
      period: 5,
      begin_ts: 1_700_000_000_000,
      open: 10,
      high: 11,
      low: 9.8,
      close: 10.5,
      volume: 100,
      amount: 1050,
    });
    captured.handler?.({
      symbol: "A_SHARE:600519",
      period: 1,
      begin_ts: 1_700_000_000_000,
      open: 1600,
      high: 1610,
      low: 1590,
      close: 1605,
      volume: 100,
      amount: 160500,
    });
    expect(onKline).not.toHaveBeenCalled();

    // 匹配帧正常透传
    const validFrame: KlinePush = {
      symbol: "A_SHARE:600000",
      period: 1,
      begin_ts: 1_700_000_060_000,
      open: 10.2,
      high: 10.6,
      low: 10.1,
      close: 10.5,
      volume: 800,
      amount: 8400,
    };
    captured.handler?.(validFrame);
    expect(onKline).toHaveBeenCalledTimes(1);
    expect(onKline).toHaveBeenCalledWith(validFrame);

    // 切换周期先退订旧订阅再建立新订阅
    rerender({ sym: "A_SHARE:600000", periodKey: "5m", minutes: 5 });
    expect(unsub).toHaveBeenCalledTimes(1);
    expect(subSpy).toHaveBeenLastCalledWith("A_SHARE:600000", "5m", expect.any(Function));

    unmount();
    expect(unsub).toHaveBeenCalledTimes(2);
    expect(wsSpy).not.toHaveBeenCalled();
  });

  it("空 symbolKey 不触发订阅", () => {
    const subSpy = vi.spyOn(realtime, "subscribeKline");
    renderHook(() => useKlineStream("", "1m", 1, vi.fn()));
    expect(subSpy).not.toHaveBeenCalled();
  });
});

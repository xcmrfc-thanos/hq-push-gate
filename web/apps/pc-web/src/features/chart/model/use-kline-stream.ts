import type { KlinePush } from "@hq/api-client";
import { useEffect, useRef } from "react";
import { realtime } from "@/shared/api";
import type { ChartPeriodKey } from "../lib/periods";

/**
 * 周期 K 线闭合帧订阅 Hook：
 * - 复用 `@hq/web-core` 全局单例 `realtime.subscribeKline(symbolKey, period, handler)`，
 *   不再创建第二条 QuoteSocket，也不再 monkey-patch `ws.send`；
 * - 仅转发匹配当前标的与周期的闭合帧，卸载或切换标的/周期时自动取消订阅。
 */
export function useKlineStream(
  symbolKey: string,
  periodKey: ChartPeriodKey,
  periodMinutes: number,
  onKline: (kline: KlinePush) => void,
): void {
  const onKlineRef = useRef(onKline);
  onKlineRef.current = onKline;

  useEffect(() => {
    if (!symbolKey) return;
    return realtime.subscribeKline(symbolKey, periodKey, (frame) => {
      if (frame.symbol === symbolKey && frame.period === periodMinutes) {
        onKlineRef.current(frame);
      }
    });
  }, [symbolKey, periodKey, periodMinutes]);
}

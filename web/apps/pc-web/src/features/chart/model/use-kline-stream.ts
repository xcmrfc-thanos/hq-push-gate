import { ApiError, isUnauthorized, type KlinePush, QuoteSocket } from "@hq/api-client";
import { useEffect, useRef } from "react";
import { api, session } from "@/shared/api";
import type { ChartPeriodKey } from "../lib/periods";

type KlineListener = (kline: KlinePush) => void;

const listeners = new Set<KlineListener>();

/** 将闭合 K 线帧分发给所有活跃图表订阅者（供 WS 回调与测试注入共用）。 */
export function dispatchKlineFrame(kline: KlinePush): void {
  for (const listener of listeners) listener(kline);
}

function resolveWsUrl(): string {
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${location.host}/ws`;
}

/** 包装原生 WebSocket，在 sub/unsub 控制帧中附带当前周期的 kline@<period> 通道。 */
function createKlineChannelSocket(url: string, channel: string): WebSocket {
  const ws = new WebSocket(url);
  const rawSend = ws.send.bind(ws);
  ws.send = (data: Parameters<WebSocket["send"]>[0]) => {
    if (typeof data === "string") {
      try {
        const parsed = JSON.parse(data) as { type?: string; channels?: string[] };
        if (parsed.type === "sub" || parsed.type === "unsub") {
          rawSend(JSON.stringify({ ...parsed, channels: [channel] }));
          return;
        }
      } catch {
        // 非 JSON 帧原样透传
      }
    }
    rawSend(data);
  };
  return ws;
}

/**
 * 周期 K 线闭合帧订阅 Hook：
 * - 登录态下建立独立 QuoteSocket 订阅 `symbolKey` + `kline@<periodKey>` 通道，接收服务端 `onKline` 闭合帧；
 * - 仅转发匹配当前标的与周期的闭合帧，卸载或切换标的/周期时自动清理。
 */
export function useKlineStream(
  symbolKey: string,
  periodKey: ChartPeriodKey,
  periodMinutes: number,
  onKline: (kline: KlinePush) => void,
): void {
  const accessToken = session((s) => s.accessToken);
  const onKlineRef = useRef(onKline);
  onKlineRef.current = onKline;

  useEffect(() => {
    const handler: KlineListener = (frame) => {
      if (frame.symbol === symbolKey && frame.period === periodMinutes) {
        onKlineRef.current(frame);
      }
    };
    listeners.add(handler);
    return () => {
      listeners.delete(handler);
    };
  }, [symbolKey, periodMinutes]);

  useEffect(() => {
    if (!accessToken || !symbolKey) return;
    const channel = `kline@${periodKey}`;
    const socket = new QuoteSocket(
      resolveWsUrl(),
      {
        onKline: (frame) => dispatchKlineFrame(frame),
      },
      {
        createSocket: (url) => createKlineChannelSocket(url, channel),
        getTicket: () => api.wsTicket().then((r) => r.ticket),
        onAuthFailure: async () => {
          try {
            return (await api.wsTicket()).ticket;
          } catch (err) {
            if (err instanceof ApiError && isUnauthorized(err.status, err.code)) return null;
            throw err;
          }
        },
      },
    );
    socket.subscribe([symbolKey]);
    socket.open();
    return () => {
      socket.reset();
    };
  }, [accessToken, symbolKey, periodKey]);
}

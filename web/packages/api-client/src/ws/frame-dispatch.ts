// WS 服务端帧解析与分发（独立于连接生命周期，控制 quote-socket 体积）。
import type { AlertPush, QuotePush } from "@hq/shared";
import type { DeliveryDeduper } from "../dedupe";
import type { ErrorData, KlinePush, PongData, ServerMsg, SubAckData, SysData } from "../wsTypes";
import { isAuthErrorFrame } from "./auth-recovery";
import type { QuoteSocketCallbacks } from "./quote-socket";

export interface FrameDispatchHooks {
  cb: QuoteSocketCallbacks;
  deduper: DeliveryDeduper;
  onAlive(): void;
  onHealthyFrame(): void;
  onRttSample(rttMs: number): void;
  onAckAlert(deliveryId: string): void;
  onKline?: (kline: KlinePush) => void;
  onDrain(): void;
  onAuthErrorFrame(): void;
}

function isKlinePush(v: unknown): v is KlinePush {
  if (typeof v !== "object" || v === null) return false;
  const k = v as Record<string, unknown>;
  return typeof k.symbol === "string" && typeof k.period === "number" && typeof k.begin_ts === "number";
}

export function dispatchServerFrame(raw: unknown, h: FrameDispatchHooks): void {
  let msg: ServerMsg;
  try {
    msg = JSON.parse(String(raw)) as ServerMsg;
  } catch {
    return;
  }
  h.onAlive();
  switch (msg.type) {
    case "pong": {
      h.onHealthyFrame();
      const pong = (msg.data ?? {}) as PongData;
      if (typeof pong.client_ts === "number" && Number.isFinite(pong.client_ts)) {
        h.onRttSample(Math.max(0, Date.now() - pong.client_ts));
      }
      break;
    }
    case "kline":
      h.onHealthyFrame();
      if (isKlinePush(msg.data)) {
        if (h.onKline) h.onKline(msg.data);
        else h.cb.onKline?.(msg.data);
      }
      break;
    case "sub_ack": {
      h.onHealthyFrame();
      const ack = (msg.data ?? {}) as SubAckData;
      if (typeof ack.action === "string" && typeof ack.count === "number") h.cb.onSubAck?.(ack);
      break;
    }
    case "quote":
      h.onHealthyFrame();
      if (Array.isArray(msg.data)) h.cb.onQuotes?.(msg.data as QuotePush[]);
      break;
    case "alert": {
      h.onHealthyFrame();
      const a = msg.data as AlertPush | undefined;
      if (!a?.deliveryId) break;
      h.onAckAlert(a.deliveryId);
      if (h.deduper.claim(a.deliveryId)) h.cb.onAlerts?.([a]);
      break;
    }
    case "sys": {
      h.onHealthyFrame();
      const sys = (msg.data ?? {}) as SysData;
      if (sys.code === "drain") h.onDrain();
      else h.cb.onSys?.(sys);
      break;
    }
    case "error": {
      const err = (msg.data ?? { code: 0, msg: "" }) as ErrorData;
      h.cb.onError?.(err);
      if (isAuthErrorFrame(err)) h.onAuthErrorFrame();
      break;
    }
    default:
      break;
  }
}

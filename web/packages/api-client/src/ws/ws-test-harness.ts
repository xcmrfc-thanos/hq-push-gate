// QuoteSocket 单测共用桩：FakeWS 与辅助工厂。
import { vi } from "vitest";
import { DeliveryDeduper } from "../dedupe";
import { QuoteSocket, type QuoteSocketCallbacks, type QuoteSocketOptions } from "./quote-socket";

export class FakeWS {
  static instances: FakeWS[] = [];
  readyState = 0;
  sent: Record<string, unknown>[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  readonly url: string;

  constructor(url: string) {
    this.url = url;
    FakeWS.instances.push(this);
  }

  send(data: string) {
    this.sent.push(JSON.parse(data));
  }

  close() {
    if (this.readyState === 3) return;
    this.readyState = 3;
    this.onclose?.();
  }

  serverOpen() {
    this.readyState = 1;
    this.onopen?.();
  }

  serverPush(msg: unknown) {
    this.onmessage?.({ data: JSON.stringify(msg) });
  }
}

export function wsAt(index: number): FakeWS {
  const inst = FakeWS.instances[index];
  if (!inst) throw new Error(`FakeWS.instances[${index}] is undefined (len=${FakeWS.instances.length})`);
  return inst;
}

export function lastWs(): FakeWS {
  return wsAt(FakeWS.instances.length - 1);
}

export function createTestSocket(
  cb: QuoteSocketCallbacks = {},
  options: Omit<QuoteSocketOptions, "createSocket"> = {},
) {
  return new QuoteSocket("ws://gw.test/ws", cb, {
    createSocket: (u) => new FakeWS(u) as unknown as WebSocket,
    document: undefined,
    random: () => 0,
    ...options,
  });
}

export function setupDefaultSocket(deduper = new DeliveryDeduper()) {
  const onAlerts = vi.fn();
  const socket = createTestSocket({ onAlerts }, { deduper });
  return { socket, onAlerts, last: lastWs };
}

export const sampleAlert = (id: string) => ({
  type: "alert",
  data: {
    deliveryId: id,
    eventId: "e",
    ruleId: "01900000-0000-7000-8000-000000000001",
    symbol: "A_SHARE:600000",
    title: "t",
    detail: "",
    ts: 1,
  },
});

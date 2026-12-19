import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DeliveryDeduper } from "./dedupe";
import { QuoteSocket } from "./ws";

class FakeWS {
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

function setup(deduper = new DeliveryDeduper()) {
  const onAlerts = vi.fn();
  const socket = new QuoteSocket(
    "ws://gw.test/ws",
    { onAlerts },
    { deduper, createSocket: (u) => new FakeWS(u) as unknown as WebSocket, document: undefined, random: () => 0 },
  );
  return { socket, onAlerts, last: () => FakeWS.instances[FakeWS.instances.length - 1] };
}

const alert = (id: string) => ({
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

beforeEach(() => {
  FakeWS.instances = [];
  vi.useFakeTimers();
});
afterEach(() => vi.useRealTimers());

describe("QuoteSocket", () => {
  it("token 走查询参数，连上后恢复全量订阅", () => {
    const { socket, last } = setup();
    socket.setToken("jwt1");
    socket.subscribe(["A_SHARE:600000"]);
    socket.open();
    expect(last().url).toBe("ws://gw.test/ws?token=jwt1");
    last().serverOpen();
    expect(last().sent).toEqual([{ type: "sub", symbols: ["A_SHARE:600000"] }]);
  });

  it("订阅按引用计数：一方取消不影响另一方", () => {
    const { socket, last } = setup();
    socket.open();
    last().serverOpen();
    socket.subscribe(["A_SHARE:600000"]);
    socket.subscribe(["A_SHARE:600000"]);
    socket.unsubscribe(["A_SHARE:600000"]);
    expect(socket.subscribed()).toEqual(["A_SHARE:600000"]);
    socket.unsubscribe(["A_SHARE:600000"]);
    expect(socket.subscribed()).toEqual([]);
    expect(last().sent.at(-1)).toEqual({ type: "unsub", symbols: ["A_SHARE:600000"] });
  });

  it("告警去重回调，但每次收到都 ACK（重发意味着上次 ACK 可能丢失）", () => {
    const { socket, onAlerts, last } = setup();
    socket.open();
    last().serverOpen();
    last().serverPush(alert("d1"));
    last().serverPush(alert("d1"));
    vi.advanceTimersByTime(1000);
    expect(onAlerts).toHaveBeenCalledTimes(1);
    expect(last().sent.filter((m) => m.type === "ack")).toEqual([
      { type: "ack", deliveryId: "d1" },
      { type: "ack", deliveryId: "d1" },
    ]);
  });

  it("ACK 限速：突发 30 条告警 1 秒内上行不超过 10 帧", () => {
    const { socket, last } = setup();
    socket.open();
    last().serverOpen();
    for (let i = 0; i < 30; i++) last().serverPush(alert(`d${i}`));
    vi.advanceTimersByTime(900);
    expect(last().sent.filter((m) => m.type === "ack").length).toBeLessThanOrEqual(10);
    vi.advanceTimersByTime(3000);
    expect(last().sent.filter((m) => m.type === "ack").length).toBe(30);
  });

  it("断线退避重连；主动 close 后旧连接的 onclose 不再触发重连", () => {
    const { socket, last } = setup();
    socket.open();
    const first = last();
    first.serverOpen();
    first.close(); // 服务端断开
    vi.advanceTimersByTime(1000);
    expect(FakeWS.instances.length).toBe(2);

    socket.close();
    socket.open(); // 登出后立即重新登录
    const before = FakeWS.instances.length;
    vi.advanceTimersByTime(120_000);
    expect(FakeWS.instances.length).toBe(before);
  });

  it("sys/drain 立即重连且不回调 onSys", () => {
    const onSys = vi.fn();
    const socket = new QuoteSocket(
      "ws://gw.test/ws",
      { onSys },
      { createSocket: (u) => new FakeWS(u) as unknown as WebSocket, random: () => 0 },
    );
    socket.open();
    FakeWS.instances[0].serverOpen();
    FakeWS.instances[0].serverPush({ type: "sys", data: { code: "drain" } });
    vi.advanceTimersByTime(600);
    expect(FakeWS.instances.length).toBe(2);
    expect(onSys).not.toHaveBeenCalled();
  });
});

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DeliveryDeduper } from "./dedupe";
import { ApiError } from "./envelope";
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
    vi.advanceTimersByTime(50);
    expect(last().sent).toEqual([{ type: "sub", symbols: ["A_SHARE:600000"] }]);
    socket.unsubscribe(["A_SHARE:600000"]);
    expect(socket.subscribed()).toEqual(["A_SHARE:600000"]);
    socket.unsubscribe(["A_SHARE:600000"]);
    expect(socket.subscribed()).toEqual([]);
    vi.advanceTimersByTime(50);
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

  it("优先用一次性 ws-ticket 握手，不再把长效 JWT 放进 URL", async () => {
    const getTicket = vi.fn(async () => "tk_abc123");
    const socket = new QuoteSocket(
      "ws://gw.test/ws",
      {},
      { getTicket, createSocket: (u) => new FakeWS(u) as unknown as WebSocket, random: () => 0 },
    );
    socket.setToken("long-lived-jwt");
    socket.open();
    await vi.advanceTimersByTimeAsync(0);
    expect(getTicket).toHaveBeenCalledTimes(1);
    expect(FakeWS.instances.length).toBe(1);
    expect(FakeWS.instances[0].url).toBe("ws://gw.test/ws?token=tk_abc123");
  });

  it("ws-ticket 接口 404 时降级使用原 token；非 404 失败不降级", async () => {
    const notFound = new QuoteSocket(
      "ws://gw.test/ws",
      {},
      {
        getTicket: async () => {
          throw new ApiError(404, 404, "not found");
        },
        createSocket: (u) => new FakeWS(u) as unknown as WebSocket,
        random: () => 0,
      },
    );
    notFound.setToken("jwt1");
    notFound.open();
    await vi.advanceTimersByTimeAsync(0);
    expect(FakeWS.instances.at(-1)?.url).toBe("ws://gw.test/ws?token=jwt1");

    FakeWS.instances = [];
    const serverError = new QuoteSocket(
      "ws://gw.test/ws",
      {},
      {
        getTicket: async () => {
          throw new ApiError(500, 50000, "boom");
        },
        createSocket: (u) => new FakeWS(u) as unknown as WebSocket,
        random: () => 0,
      },
    );
    serverError.setToken("jwt1");
    serverError.open();
    await vi.advanceTimersByTimeAsync(0);
    expect(FakeWS.instances.length).toBe(0);
  });

  it("连续 2 次 2s 内被关闭触发 onAuthFailure 换票，换票成功继续连接", async () => {
    const onAuthFailure = vi.fn(async () => "tk_refreshed");
    const socket = new QuoteSocket(
      "ws://gw.test/ws",
      {},
      {
        getTicket: async () => "tk_first",
        onAuthFailure,
        createSocket: (u) => new FakeWS(u) as unknown as WebSocket,
        random: () => 0,
      },
    );
    socket.open();
    await vi.advanceTimersByTimeAsync(0);
    const first = FakeWS.instances[0];
    first.serverOpen();
    first.close(); // 第 1 次快速断线
    await vi.advanceTimersByTimeAsync(600);
    const second = FakeWS.instances[1];
    expect(second).toBeTruthy();
    second.serverOpen();
    second.close(); // 第 2 次快速断线 → 触发刷新
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(1);
    const third = FakeWS.instances[2];
    expect(third?.url).toBe("ws://gw.test/ws?token=tk_refreshed");
  });

  it("onAuthFailure 返回 null 时停止重连并切到 auth_expired", async () => {
    const onAuthFailure = vi.fn(async () => null);
    const states: string[] = [];
    const socket = new QuoteSocket(
      "ws://gw.test/ws",
      { onStateChange: (s) => states.push(s) },
      { onAuthFailure, createSocket: (u) => new FakeWS(u) as unknown as WebSocket, random: () => 0 },
    );
    socket.open();
    FakeWS.instances[0].serverOpen();
    FakeWS.instances[0].close();
    vi.advanceTimersByTime(600);
    FakeWS.instances[1].serverOpen();
    FakeWS.instances[1].close();
    await vi.advanceTimersByTimeAsync(0);
    expect(socket.getState()).toBe("auth_expired");
    expect(states.at(-1)).toBe("auth_expired");
    const n = FakeWS.instances.length;
    await vi.advanceTimersByTimeAsync(120_000);
    expect(FakeWS.instances.length).toBe(n);
  });

  it("断网期间连续快速断线不触发 onAuthFailure，按普通退避重连", () => {
    const onAuthFailure = vi.fn(async () => null);
    const states: string[] = [];
    const socket = new QuoteSocket(
      "ws://gw.test/ws",
      { onStateChange: (s) => states.push(s) },
      {
        onAuthFailure,
        isOnline: () => false,
        createSocket: (u) => new FakeWS(u) as unknown as WebSocket,
        random: () => 0,
      },
    );
    socket.open();
    FakeWS.instances[0].close();
    vi.advanceTimersByTime(600);
    expect(FakeWS.instances.length).toBe(2);
    FakeWS.instances[1].close();
    expect(onAuthFailure).not.toHaveBeenCalled();
    expect(socket.getState()).toBe("closed");
    expect(states).not.toContain("auth_expired");
    vi.advanceTimersByTime(5000);
    expect(FakeWS.instances.length).toBeGreaterThanOrEqual(3);
  });

  it("onAuthFailure 抛网络异常时不进入 auth_expired，按退避继续重连", async () => {
    const onAuthFailure = vi.fn(async () => {
      throw new TypeError("network down");
    });
    const states: string[] = [];
    const socket = new QuoteSocket(
      "ws://gw.test/ws",
      { onStateChange: (s) => states.push(s) },
      { onAuthFailure, createSocket: (u) => new FakeWS(u) as unknown as WebSocket, random: () => 0 },
    );
    socket.open();
    FakeWS.instances[0].close();
    vi.advanceTimersByTime(600);
    FakeWS.instances[1].close();
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(1);
    expect(socket.getState()).toBe("closed");
    expect(states).not.toContain("auth_expired");
    const before = FakeWS.instances.length;
    await vi.advanceTimersByTimeAsync(500);
    expect(FakeWS.instances.length).toBe(before);
    await vi.advanceTimersByTimeAsync(500);
    expect(FakeWS.instances.length).toBe(before + 1);
  });

  it("持续 error 401 帧按指数退避受控重试，超过上限停在 auth_expired，无 0ms 紧循环", async () => {
    let seq = 0;
    const onAuthFailure = vi.fn(async () => `tk_retry_${++seq}`);
    const socket = new QuoteSocket(
      "ws://gw.test/ws",
      {},
      { onAuthFailure, createSocket: (u) => new FakeWS(u) as unknown as WebSocket, random: () => 0 },
    );
    socket.open();
    FakeWS.instances[0].serverOpen();
    FakeWS.instances[0].serverPush({ type: "error", data: { code: 40101, msg: "token expired" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(1);
    // 不会在 0ms 立即重连：首个退避窗口 1000ms
    expect(FakeWS.instances.length).toBe(1);
    await vi.advanceTimersByTimeAsync(999);
    expect(FakeWS.instances.length).toBe(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(FakeWS.instances.length).toBe(2);

    FakeWS.instances[1].serverOpen();
    FakeWS.instances[1].serverPush({ type: "error", data: { code: 40101, msg: "token expired" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(2);
    expect(FakeWS.instances.length).toBe(2);
    await vi.advanceTimersByTimeAsync(1999);
    expect(FakeWS.instances.length).toBe(2);
    await vi.advanceTimersByTimeAsync(1);
    expect(FakeWS.instances.length).toBe(3);

    FakeWS.instances[2].serverOpen();
    FakeWS.instances[2].serverPush({ type: "error", data: { code: 40101, msg: "token expired" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(3);
    await vi.advanceTimersByTimeAsync(3999);
    expect(FakeWS.instances.length).toBe(3);
    await vi.advanceTimersByTimeAsync(1);
    expect(FakeWS.instances.length).toBe(4);

    FakeWS.instances[3].serverOpen();
    FakeWS.instances[3].serverPush({ type: "error", data: { code: 40101, msg: "token expired" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(3);
    expect(socket.getState()).toBe("auth_expired");
    const n = FakeWS.instances.length;
    await vi.advanceTimersByTimeAsync(120_000);
    expect(FakeWS.instances.length).toBe(n);
  });

  it("error 认证帧触发 onAuthFailure，非认证 error 帧仅回调 onError", async () => {
    const onError = vi.fn();
    const onAuthFailure = vi.fn(async () => null);
    const socket = new QuoteSocket(
      "ws://gw.test/ws",
      { onError },
      { onAuthFailure, createSocket: (u) => new FakeWS(u) as unknown as WebSocket, random: () => 0 },
    );
    socket.open();
    FakeWS.instances[0].serverOpen();
    FakeWS.instances[0].serverPush({ type: "error", data: { code: 40001, msg: "invalid symbol: BAD" } });
    expect(onError).toHaveBeenCalledWith({ code: 40001, msg: "invalid symbol: BAD" });
    expect(onAuthFailure).not.toHaveBeenCalled();

    FakeWS.instances[0].serverPush({ type: "error", data: { code: 40101, msg: "token expired" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(1);
    expect(socket.getState()).toBe("auth_expired");
  });

  it("超过 2.5 个心跳周期无任何服务端帧判定半开并主动关闭重连", async () => {
    const { socket, last } = setup();
    socket.open();
    last().serverOpen();
    vi.advanceTimersByTime(90_000);
    expect(last().sent.filter((m) => m.type === "ping").length).toBe(3);
    expect(last().readyState).toBe(3);
    vi.advanceTimersByTime(600);
    expect(FakeWS.instances.length).toBe(2);
  });

  it("subscribe/unsubscribe 在 50ms 窗口内合并为单帧", () => {
    const { socket, last } = setup();
    socket.open();
    last().serverOpen();
    socket.subscribe(["A_SHARE:600000"]);
    socket.subscribe(["A_SHARE:600001"]);
    expect(last().sent).toEqual([]);
    vi.advanceTimersByTime(50);
    expect(last().sent).toEqual([{ type: "sub", symbols: ["A_SHARE:600000", "A_SHARE:600001"] }]);
    socket.unsubscribe(["A_SHARE:600000"]);
    socket.unsubscribe(["A_SHARE:600001"]);
    vi.advanceTimersByTime(50);
    expect(last().sent.at(-1)).toEqual({ type: "unsub", symbols: ["A_SHARE:600000", "A_SHARE:600001"] });
  });

  it("ack 队列按 Set 去重且上限 500；close 保留待发 ACK，reset 清空", () => {
    const { socket, last } = setup();
    socket.ack("d1");
    socket.ack("d1");
    socket.open();
    last().serverOpen();
    vi.advanceTimersByTime(500);
    expect(
      last()
        .sent.filter((m) => m.type === "ack")
        .map((m) => m.deliveryId),
    ).toEqual(["d1"]);

    // close 后重连继续发送未发出的 ACK
    const first = last();
    first.close();
    socket.ack("d2");
    socket.close();
    socket.open();
    last().serverOpen();
    vi.advanceTimersByTime(1000);
    expect(
      last()
        .sent.filter((m) => m.type === "ack")
        .map((m) => m.deliveryId),
    ).toEqual(["d2"]);

    // reset 清空待发 ACK
    socket.close();
    socket.ack("d3");
    socket.reset();
    socket.open();
    last().serverOpen();
    vi.advanceTimersByTime(2000);
    expect(last().sent.filter((m) => m.type === "ack")).toEqual([]);
  });

  it("ack 队列超过 500 条时淘汰最旧待确认项，保持有界", () => {
    const { socket, last } = setup();
    for (let i = 0; i < 505; i++) socket.ack(`d${i}`);
    socket.open();
    last().serverOpen();
    vi.advanceTimersByTime(60_000);
    const acks = last()
      .sent.filter((m) => m.type === "ack")
      .map((m) => m.deliveryId);
    expect(acks.length).toBe(500);
    expect(acks[0]).toBe("d5");
    expect(acks.at(-1)).toBe("d504");
  });

  it("ping 携带 client_ts，pong 回显计算并暴露 lastRttMs", () => {
    const onRtt = vi.fn();
    const socket = new QuoteSocket(
      "ws://gw.test/ws",
      { onRtt },
      { createSocket: (u) => new FakeWS(u) as unknown as WebSocket, random: () => 0 },
    );
    expect(socket.lastRttMs).toBeNull();
    expect(socket.getLastRttMs()).toBeNull();
    socket.open();
    const ws = FakeWS.instances[0];
    ws.serverOpen();
    vi.advanceTimersByTime(30_000);
    const ping = ws.sent.find((m) => m.type === "ping");
    expect(ping).toMatchObject({ type: "ping", data: { client_ts: expect.any(Number) } });
    const sentTs = (ping?.data as { client_ts: number }).client_ts;
    vi.advanceTimersByTime(120);
    ws.serverPush({ type: "pong", data: { client_ts: sentTs } });
    expect(socket.lastRttMs).toBe(120);
    expect(socket.getLastRttMs()).toBe(120);
    expect(onRtt).toHaveBeenCalledWith(120);

    socket.reset();
    expect(socket.lastRttMs).toBeNull();
    expect(onRtt).toHaveBeenLastCalledWith(null);
  });

  it("识别 sub_ack 确认帧并回调 onSubAck；非法 data 忽略", () => {
    const onSubAck = vi.fn();
    const socket = new QuoteSocket(
      "ws://gw.test/ws",
      { onSubAck },
      { createSocket: (u) => new FakeWS(u) as unknown as WebSocket, random: () => 0 },
    );
    socket.open();
    const ws = FakeWS.instances[0];
    ws.serverOpen();
    ws.serverPush({ type: "sub_ack", data: { action: "subscribe", count: 3 } });
    expect(onSubAck).toHaveBeenCalledWith({ action: "subscribe", count: 3 });
    ws.serverPush({ type: "sub_ack", data: { action: "subscribe" } });
    expect(onSubAck).toHaveBeenCalledTimes(1);
  });
});

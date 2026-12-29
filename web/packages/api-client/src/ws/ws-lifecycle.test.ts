import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createTestSocket, FakeWS, setupDefaultSocket, wsAt } from "./ws-test-harness";

beforeEach(() => {
  FakeWS.instances = [];
  vi.useFakeTimers();
});
afterEach(() => vi.useRealTimers());

describe("QuoteSocket 生命周期、心跳 RTT 与帧分发", () => {
  it("token 走查询参数，连上后恢复全量订阅", () => {
    const { socket, last } = setupDefaultSocket();
    socket.setToken("jwt1");
    socket.subscribe(["A_SHARE:600000"]);
    socket.open();
    expect(last().url).toBe("ws://gw.test/ws?token=jwt1");
    last().serverOpen();
    expect(last().sent).toEqual([{ type: "sub", symbols: ["A_SHARE:600000"] }]);
  });

  it("断线退避重连；主动 close 后旧连接的 onclose 不再触发重连", () => {
    const { socket, last } = setupDefaultSocket();
    socket.open();
    const first = last();
    first.serverOpen();
    first.close();
    vi.advanceTimersByTime(1000);
    expect(FakeWS.instances.length).toBe(2);

    socket.close();
    socket.open();
    const before = FakeWS.instances.length;
    vi.advanceTimersByTime(120_000);
    expect(FakeWS.instances.length).toBe(before);
  });

  it("sys/drain 立即重连且不回调 onSys", () => {
    const onSys = vi.fn();
    const socket = createTestSocket({ onSys });
    socket.open();
    wsAt(0).serverOpen();
    wsAt(0).serverPush({ type: "sys", data: { code: "drain" } });
    vi.advanceTimersByTime(600);
    expect(FakeWS.instances.length).toBe(2);
    expect(onSys).not.toHaveBeenCalled();
  });

  it("超过 2.5 个心跳周期无任何服务端帧判定半开并主动关闭重连", () => {
    const { socket, last } = setupDefaultSocket();
    socket.open();
    last().serverOpen();
    vi.advanceTimersByTime(90_000);
    expect(last().sent.filter((m) => m.type === "ping").length).toBe(3);
    expect(last().readyState).toBe(3);
    vi.advanceTimersByTime(600);
    expect(FakeWS.instances.length).toBe(2);
  });

  it("ping/pong 计算 RTT；close()、onclose 与 reset() 均清空 lastRttMs 并回调 onRtt(null)", () => {
    const onRtt = vi.fn();
    const socket = createTestSocket({ onRtt });
    expect(socket.lastRttMs).toBeNull();
    socket.open();
    const first = wsAt(0);
    first.serverOpen();
    vi.advanceTimersByTime(30_000);
    const ping = first.sent.find((m) => m.type === "ping");
    expect(ping).toMatchObject({ type: "ping", data: { client_ts: expect.any(Number) } });
    const sentTs = (ping?.data as { client_ts: number }).client_ts;
    vi.advanceTimersByTime(120);
    first.serverPush({ type: "pong", data: { client_ts: sentTs } });
    expect(socket.lastRttMs).toBe(120);
    expect(onRtt).toHaveBeenCalledWith(120);

    // 服务端断连（onclose）清空 RTT
    first.close();
    expect(socket.lastRttMs).toBeNull();
    expect(onRtt).toHaveBeenLastCalledWith(null);

    // 重连后再次测得 RTT，主动 close() 同样清空 RTT
    vi.advanceTimersByTime(1000);
    const second = wsAt(1);
    second.serverOpen();
    vi.advanceTimersByTime(30_000);
    const ping2 = second.sent.find((m) => m.type === "ping");
    const sentTs2 = (ping2?.data as { client_ts: number }).client_ts;
    vi.advanceTimersByTime(80);
    second.serverPush({ type: "pong", data: { client_ts: sentTs2 } });
    expect(socket.lastRttMs).toBe(80);

    socket.close();
    expect(socket.lastRttMs).toBeNull();
    expect(onRtt).toHaveBeenLastCalledWith(null);
  });

  it("分发 kline 帧到 onKline，忽略畸形 kline data", () => {
    const onKline = vi.fn();
    const socket = createTestSocket({ onKline });
    socket.open();
    const ws = wsAt(0);
    ws.serverOpen();
    const bar = {
      symbol: "A_SHARE:600000",
      period: 1,
      begin_ts: 1_700_000_000_000,
      open: 10,
      high: 11,
      low: 9.5,
      close: 10.5,
      volume: 1000,
      amount: 10500,
    };
    ws.serverPush({ type: "kline", data: bar });
    expect(onKline).toHaveBeenCalledWith(bar);
    ws.serverPush({ type: "kline", data: { bad: true } });
    expect(onKline).toHaveBeenCalledTimes(1);
  });

  it("识别 sub_ack 确认帧并回调 onSubAck；非法 data 忽略", () => {
    const onSubAck = vi.fn();
    const socket = createTestSocket({ onSubAck });
    socket.open();
    const ws = wsAt(0);
    ws.serverOpen();
    ws.serverPush({ type: "sub_ack", data: { action: "subscribe", count: 3 } });
    expect(onSubAck).toHaveBeenCalledWith({ action: "subscribe", count: 3 });
    ws.serverPush({ type: "sub_ack", data: { action: "subscribe" } });
    expect(onSubAck).toHaveBeenCalledTimes(1);
  });
});

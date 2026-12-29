import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { FakeWS, sampleAlert, setupDefaultSocket } from "./ws-test-harness";

beforeEach(() => {
  FakeWS.instances = [];
  vi.useFakeTimers();
});
afterEach(() => vi.useRealTimers());

describe("QuoteSocket 订阅合帧与 ACK 限速队列", () => {
  it("订阅按引用计数：一方取消不影响另一方", () => {
    const { socket, last } = setupDefaultSocket();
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

  it("subscribe/unsubscribe 在 50ms 窗口内合并为单帧", () => {
    const { socket, last } = setupDefaultSocket();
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

  it("告警去重回调，但每次收到都 ACK（重发意味着上次 ACK 可能丢失）", () => {
    const { socket, onAlerts, last } = setupDefaultSocket();
    socket.open();
    last().serverOpen();
    last().serverPush(sampleAlert("d1"));
    last().serverPush(sampleAlert("d1"));
    vi.advanceTimersByTime(1000);
    expect(onAlerts).toHaveBeenCalledTimes(1);
    expect(last().sent.filter((m) => m.type === "ack")).toEqual([
      { type: "ack", deliveryId: "d1" },
      { type: "ack", deliveryId: "d1" },
    ]);
  });

  it("ACK 限速：突发 30 条告警 1 秒内上行不超过 10 帧", () => {
    const { socket, last } = setupDefaultSocket();
    socket.open();
    last().serverOpen();
    for (let i = 0; i < 30; i++) last().serverPush(sampleAlert(`d${i}`));
    vi.advanceTimersByTime(900);
    expect(last().sent.filter((m) => m.type === "ack").length).toBeLessThanOrEqual(10);
    vi.advanceTimersByTime(3000);
    expect(last().sent.filter((m) => m.type === "ack").length).toBe(30);
  });

  it("ack 队列按 Set 去重且上限 500；close 保留待发 ACK，reset 清空", () => {
    const { socket, last } = setupDefaultSocket();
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

    socket.close();
    socket.ack("d3");
    socket.reset();
    socket.open();
    last().serverOpen();
    vi.advanceTimersByTime(2000);
    expect(last().sent.filter((m) => m.type === "ack")).toEqual([]);
  });

  it("ack 队列超过 500 条时淘汰最旧待确认项，保持有界", () => {
    const { socket, last } = setupDefaultSocket();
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
});

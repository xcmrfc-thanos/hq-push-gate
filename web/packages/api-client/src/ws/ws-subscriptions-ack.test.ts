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

  it("原生 channels 订阅/退订支持引用计数与断线重连全量恢复，且缺省 channels 保持旧帧格式", () => {
    const { socket, last } = setupDefaultSocket();
    socket.open();
    last().serverOpen();

    // 仅订阅标的（省略 channels）：帧内不含 channels 字段
    socket.subscribe(["A_SHARE:600000"]);
    vi.advanceTimersByTime(50);
    expect(last().sent).toEqual([{ type: "sub", symbols: ["A_SHARE:600000"] }]);

    // 叠加订阅同一标的 + kline@5m 通道：仅差量发送新增通道
    socket.subscribe(["A_SHARE:600000"], ["kline@5m"]);
    vi.advanceTimersByTime(50);
    expect(last().sent.at(-1)).toEqual({ type: "sub", channels: ["kline@5m"] });
    expect(socket.subscribedChannels()).toEqual(["kline@5m"]);

    // 第二方重复订阅同一通道，一方退订不影响通道
    socket.subscribe(["A_SHARE:600519"], ["kline@5m"]);
    vi.advanceTimersByTime(50);
    expect(last().sent.at(-1)).toEqual({ type: "sub", symbols: ["A_SHARE:600519"] });

    socket.unsubscribe(["A_SHARE:600519"], ["kline@5m"]);
    vi.advanceTimersByTime(50);
    expect(last().sent.at(-1)).toEqual({ type: "unsub", symbols: ["A_SHARE:600519"] });
    expect(socket.subscribedChannels()).toEqual(["kline@5m"]);

    // 断线重连后全量恢复 symbols + channels
    last().close();
    vi.advanceTimersByTime(1000);
    last().serverOpen();
    expect(last().sent).toEqual([{ type: "sub", symbols: ["A_SHARE:600000"], channels: ["kline@5m"] }]);

    // 退订通道后，仅发送 channels unsub，保留 symbol 订阅
    socket.unsubscribe(["A_SHARE:600000"], ["kline@5m"]);
    vi.advanceTimersByTime(50);
    expect(last().sent.at(-1)).toEqual({ type: "unsub", channels: ["kline@5m"] });
    expect(socket.subscribed()).toEqual(["A_SHARE:600000"]);
    expect(socket.subscribedChannels()).toEqual([]);
  });

  it("onKline(listener) 动态注册监听并支持取消订阅", () => {
    const { socket, last } = setupDefaultSocket();
    const l1 = vi.fn();
    const l2 = vi.fn();
    const off1 = socket.onKline(l1);
    socket.onKline(l2);

    socket.open();
    last().serverOpen();
    const frame = {
      symbol: "A_SHARE:600519",
      period: 5,
      begin_ts: 1_700_000_000_000,
      open: 1680,
      high: 1690,
      low: 1675,
      close: 1688,
      volume: 1200,
      amount: 2_000_000,
    };
    last().serverPush({ type: "kline", data: frame });
    expect(l1).toHaveBeenCalledWith(frame);
    expect(l2).toHaveBeenCalledWith(frame);

    off1();
    last().serverPush({ type: "kline", data: frame });
    expect(l1).toHaveBeenCalledTimes(1);
    expect(l2).toHaveBeenCalledTimes(2);
  });
});

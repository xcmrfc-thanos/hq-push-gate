import { type ApiClient, ApiError } from "@hq/api-client";
import type { AlertRecord, QuoteSnapshot } from "@hq/shared";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRealtime } from "./realtime";

class FakeWS {
  static last: FakeWS;
  readyState = 0;
  sent: Record<string, unknown>[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  readonly url: string;
  constructor(url = "") {
    this.url = url;
    FakeWS.last = this;
  }
  send(data: string) {
    this.sent.push(JSON.parse(data));
  }
  close() {
    this.readyState = 3;
    this.onclose?.();
  }
}

const record = (id: string, ts: string): AlertRecord => ({
  delivery_id: id,
  event_id: "e",
  rule_id: "01900000-0000-7000-8000-000000000001",
  market: "A_SHARE",
  symbol: "600000",
  title: id,
  trigger_at: ts,
  cursor_id: 1,
});

function setup(pages: AlertRecord[][] = [[]]) {
  const snapshot = vi.fn(
    async (_m: string, symbols: readonly string[]): Promise<QuoteSnapshot[]> =>
      symbols.map((s) => ({ symbol: s, last: 10, pct: 1, vol: 100, ts: 1000 })),
  );
  let page = 0;
  const pullAlerts = vi.fn(async (cursor: number) => {
    const items = pages[page++] ?? [];
    return { items, next_cursor: cursor + items.length };
  });
  const wsTicket = vi.fn(async () => ({ ticket: "tk_default", expires_in: 60 }));
  const api = { snapshot, pullAlerts, wsTicket } as unknown as ApiClient;
  const rt = createRealtime({
    api,
    wsUrl: "ws://gw.test/ws",
    socketOptions: { createSocket: (u) => new FakeWS(u) as unknown as WebSocket, random: () => 0 },
  });
  const connect = async () => {
    rt.start();
    await vi.advanceTimersByTimeAsync(0);
    const ws = FakeWS.last;
    ws.readyState = 1;
    ws.onopen?.();
    await vi.advanceTimersByTimeAsync(3000);
  };
  return { rt, api: { snapshot, pullAlerts, wsTicket }, connect };
}

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe("createRealtime", () => {
  it("未建连前订阅不重复拉快照，建连 open 后拉取一次；已 open 时新增订阅立即拉快照；退订后移除行情", async () => {
    const { rt, api, connect } = setup();
    const unsubInitial = rt.subscribe(["A_SHARE:600000"]);
    await vi.advanceTimersByTimeAsync(100);
    // 建连前不提前拉快照，消除首屏挂载 + onopen 重复请求
    expect(api.snapshot).not.toHaveBeenCalled();

    await connect();
    expect(api.snapshot).toHaveBeenCalledTimes(1);
    expect(api.snapshot).toHaveBeenCalledWith("A_SHARE", ["600000"]);
    expect(rt.store.getState().quotes["A_SHARE:600000"]?.ts).toBe(1000);

    // 连接已 open 时新增订阅立即拉快照
    const unsubSecond = rt.subscribe(["A_SHARE:600519"]);
    await vi.advanceTimersByTimeAsync(50);
    expect(api.snapshot).toHaveBeenCalledTimes(2);
    expect(api.snapshot).toHaveBeenLastCalledWith("A_SHARE", ["600519"]);
    expect(rt.store.getState().quotes["A_SHARE:600519"]?.ts).toBe(1000);

    // 晚到的旧 ts 不覆盖新值
    FakeWS.last.onmessage?.({
      data: JSON.stringify({ type: "quote", data: [{ symbol: "A_SHARE:600000", last: 9, pct: -1, vol: 50, ts: 900 }] }),
    });
    await vi.advanceTimersByTimeAsync(50);
    expect(rt.store.getState().quotes["A_SHARE:600000"]?.ts).toBe(1000);

    unsubInitial();
    unsubSecond();
    expect(rt.store.getState().quotes).toEqual({});
  });

  it("突发多帧行情通过 rAF 合批，仅触发 1 次 Zustand setState 更新", async () => {
    const { rt, connect } = setup();
    await connect();
    rt.subscribe(["A_SHARE:600000", "A_SHARE:600519"]);
    await vi.advanceTimersByTimeAsync(50);

    const listener = vi.fn();
    const unsubStore = rt.store.subscribe(listener);

    // 连续推送 5 帧行情（同帧窗口内）
    for (let i = 1; i <= 5; i++) {
      FakeWS.last.onmessage?.({
        data: JSON.stringify({
          type: "quote",
          data: [
            { symbol: "A_SHARE:600000", last: 10 + i, pct: i, vol: 100 * i, ts: 2000 + i },
            { symbol: "A_SHARE:600519", last: 1600 + i, pct: i * 0.5, vol: 50 * i, ts: 2000 + i },
          ],
        }),
      });
    }
    expect(listener).not.toHaveBeenCalled();

    await vi.advanceTimersByTimeAsync(20);
    expect(listener).toHaveBeenCalledTimes(1);
    expect(rt.store.getState().quotes["A_SHARE:600000"]?.last).toBe(15);
    expect(rt.store.getState().quotes["A_SHARE:600519"]?.last).toBe(1605);
    unsubStore();
  });

  it("无 requestAnimationFrame 时自动降级 16ms timer 合批刷新", async () => {
    const origRaf = globalThis.requestAnimationFrame;
    // @ts-expect-error 模拟无 rAF 的 Node 环境
    globalThis.requestAnimationFrame = undefined;
    try {
      const { rt, connect } = setup();
      await connect();
      rt.subscribe(["A_SHARE:600000"]);
      await vi.advanceTimersByTimeAsync(50);

      const listener = vi.fn();
      const unsubStore = rt.store.subscribe(listener);
      FakeWS.last.onmessage?.({
        data: JSON.stringify({
          type: "quote",
          data: [{ symbol: "A_SHARE:600000", last: 11, pct: 2, vol: 200, ts: 3001 }],
        }),
      });
      FakeWS.last.onmessage?.({
        data: JSON.stringify({
          type: "quote",
          data: [{ symbol: "A_SHARE:600000", last: 12, pct: 3, vol: 300, ts: 3002 }],
        }),
      });
      expect(listener).not.toHaveBeenCalled();
      await vi.advanceTimersByTimeAsync(16);
      expect(listener).toHaveBeenCalledTimes(1);
      expect(rt.store.getState().quotes["A_SHARE:600000"]?.last).toBe(12);
      unsubStore();
    } finally {
      globalThis.requestAnimationFrame = origRaf;
    }
  });

  it("subscribeKline 复用全局单条 QuoteSocket 订阅周期通道并按标的与周期过滤分发", async () => {
    const { rt, connect } = setup();
    await connect();
    const ws = FakeWS.last;
    const handler = vi.fn();

    const unsub = rt.subscribeKline("A_SHARE:600519", "5m", handler);
    await vi.advanceTimersByTimeAsync(50);
    expect(ws.sent.at(-1)).toEqual({ type: "sub", symbols: ["A_SHARE:600519"], channels: ["kline@5m"] });
    // 未新建第二条 WebSocket
    expect(FakeWS.last).toBe(ws);

    const matched = {
      symbol: "A_SHARE:600519",
      period: 5,
      begin_ts: 1_700_000_000_000,
      open: 1680,
      high: 1690,
      low: 1675,
      close: 1688,
      volume: 1000,
      amount: 1_688_000,
    };
    const wrongPeriod = { ...matched, period: 1 };
    const wrongSymbol = { ...matched, symbol: "A_SHARE:600000" };
    ws.onmessage?.({ data: JSON.stringify({ type: "kline", data: wrongPeriod }) });
    ws.onmessage?.({ data: JSON.stringify({ type: "kline", data: wrongSymbol }) });
    ws.onmessage?.({ data: JSON.stringify({ type: "kline", data: matched }) });
    expect(handler).toHaveBeenCalledTimes(1);
    expect(handler).toHaveBeenCalledWith(matched);

    unsub();
    await vi.advanceTimersByTimeAsync(50);
    expect(ws.sent.at(-1)).toEqual({ type: "unsub", symbols: ["A_SHARE:600519"], channels: ["kline@5m"] });
  });

  it("连上后补拉：与 WS 推送共用去重，补拉项全部经 WS 回执，告警按时间倒序", async () => {
    const { rt, connect } = setup([[record("d1", "2026-01-01T00:00:01Z"), record("d2", "2026-01-01T00:00:02Z")]]);
    await connect();

    const alerts = rt.store.getState().alerts;
    expect(alerts.map((a) => a.deliveryId)).toEqual(["d2", "d1"]);
    expect(alerts.every((a) => !a.read)).toBe(true);

    // WS 再推同一投递：不重复入列，但仍回执
    FakeWS.last.onmessage?.({
      data: JSON.stringify({ type: "alert", data: { deliveryId: "d1", ts: 1, symbol: "A_SHARE:600000" } }),
    });
    await vi.advanceTimersByTimeAsync(3000);
    expect(rt.store.getState().alerts).toHaveLength(2);
    expect(FakeWS.last.sent.filter((m) => m.type === "ack").map((m) => m.deliveryId)).toEqual(["d1", "d2", "d1"]);
  });

  it("按游标翻页补拉直到不足一页", async () => {
    const full = Array.from({ length: 100 }, (_, i) => record(`p${i}`, "2026-01-01T00:00:00Z"));
    const { api, connect } = setup([full, [record("tail", "2026-01-01T00:00:00Z")]]);
    await connect();
    expect(api.pullAlerts.mock.calls.map((c) => c[0])).toEqual([0, 100]);
  });

  it("已读是本地状态；reset 清空数据", async () => {
    const { rt, connect } = setup([[record("d1", "2026-01-01T00:00:01Z")]]);
    await connect();
    rt.markAllRead();
    expect(rt.store.getState().alerts[0]?.read).toBe(true);
    rt.reset();
    expect(rt.store.getState()).toMatchObject({ connection: "closed", quotes: {}, alerts: [] });
  });

  it("建连优先换取一次性 ws-ticket 放进 token 查询参数", async () => {
    const { api, connect } = setup();
    api.wsTicket.mockResolvedValueOnce({ ticket: "tk_live", expires_in: 60 });
    await connect();
    expect(api.wsTicket).toHaveBeenCalledTimes(1);
    expect(FakeWS.last.url).toBe("ws://gw.test/ws?token=tk_live");
  });

  it("换票遇到网络异常不判 auth_expired，按退避继续重连", async () => {
    const { rt, api } = setup();
    rt.start();
    await vi.advanceTimersByTimeAsync(0);
    const first = FakeWS.last;
    first.close();
    await vi.advanceTimersByTimeAsync(600);
    const second = FakeWS.last;
    expect(second).not.toBe(first);
    api.wsTicket.mockRejectedValueOnce(new TypeError("network down"));
    second.close();
    await vi.advanceTimersByTimeAsync(0);
    expect(rt.store.getState().connection).toBe("closed");
    const before = FakeWS.last;
    await vi.advanceTimersByTimeAsync(999);
    expect(FakeWS.last).toBe(before);
    await vi.advanceTimersByTimeAsync(1);
    expect(FakeWS.last).not.toBe(before);
  });

  it("换票接口明确 401 时停在 auth_expired 并停止重连", async () => {
    const { rt, api } = setup();
    rt.start();
    await vi.advanceTimersByTimeAsync(0);
    const first = FakeWS.last;
    first.close();
    await vi.advanceTimersByTimeAsync(600);
    const second = FakeWS.last;
    api.wsTicket.mockRejectedValueOnce(new ApiError(401, 40101, "unauthorized"));
    second.close();
    await vi.advanceTimersByTimeAsync(0);
    expect(rt.store.getState().connection).toBe("auth_expired");
    const stopped = FakeWS.last;
    await vi.advanceTimersByTimeAsync(120_000);
    expect(FakeWS.last).toBe(stopped);
  });
});

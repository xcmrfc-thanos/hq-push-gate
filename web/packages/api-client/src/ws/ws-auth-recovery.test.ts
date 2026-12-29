import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../envelope";
import { createTestSocket, FakeWS, wsAt } from "./ws-test-harness";

beforeEach(() => {
  FakeWS.instances = [];
  vi.useFakeTimers();
});
afterEach(() => vi.useRealTimers());

describe("QuoteSocket 票据握手与鉴权恢复", () => {
  it("优先用一次性 ws-ticket 握手，不再把长效 JWT 放进 URL", async () => {
    const getTicket = vi.fn(async () => "tk_abc123");
    const socket = createTestSocket({}, { getTicket });
    socket.setToken("long-lived-jwt");
    socket.open();
    await vi.advanceTimersByTimeAsync(0);
    expect(getTicket).toHaveBeenCalledTimes(1);
    expect(FakeWS.instances.length).toBe(1);
    expect(wsAt(0).url).toBe("ws://gw.test/ws?token=tk_abc123");
  });

  it("ws-ticket 404 或 5xx 均不降级回裸 JWT，改走退避重连", async () => {
    const notFound = createTestSocket(
      {},
      {
        getTicket: async () => {
          throw new ApiError(404, 404, "not found");
        },
      },
    );
    notFound.setToken("jwt1");
    notFound.open();
    await vi.advanceTimersByTimeAsync(0);
    expect(FakeWS.instances.length).toBe(0);

    const serverError = createTestSocket(
      {},
      {
        getTicket: async () => {
          throw new ApiError(500, 50000, "boom");
        },
      },
    );
    serverError.setToken("jwt1");
    serverError.open();
    await vi.advanceTimersByTimeAsync(0);
    expect(FakeWS.instances.length).toBe(0);
  });

  it("连续 2 次 2s 内被关闭触发 onAuthFailure 换票，换票成功继续连接", async () => {
    const onAuthFailure = vi.fn(async () => "tk_refreshed");
    const socket = createTestSocket({}, { getTicket: async () => "tk_first", onAuthFailure });
    socket.open();
    await vi.advanceTimersByTimeAsync(0);
    wsAt(0).serverOpen();
    wsAt(0).close();
    await vi.advanceTimersByTimeAsync(600);
    wsAt(1).serverOpen();
    wsAt(1).close();
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(1);
    expect(wsAt(2).url).toBe("ws://gw.test/ws?token=tk_refreshed");
  });

  it("onAuthFailure 返回 null 时停止重连并切到 auth_expired", async () => {
    const onAuthFailure = vi.fn(async () => null);
    const states: string[] = [];
    const socket = createTestSocket({ onStateChange: (s) => states.push(s) }, { onAuthFailure });
    socket.open();
    wsAt(0).serverOpen();
    wsAt(0).close();
    vi.advanceTimersByTime(600);
    wsAt(1).serverOpen();
    wsAt(1).close();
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
    const socket = createTestSocket({ onStateChange: (s) => states.push(s) }, { onAuthFailure, isOnline: () => false });
    socket.open();
    wsAt(0).close();
    vi.advanceTimersByTime(600);
    expect(FakeWS.instances.length).toBe(2);
    wsAt(1).close();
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
    const socket = createTestSocket({ onStateChange: (s) => states.push(s) }, { onAuthFailure });
    socket.open();
    wsAt(0).close();
    vi.advanceTimersByTime(600);
    wsAt(1).close();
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
    const socket = createTestSocket({}, { onAuthFailure });
    socket.open();
    wsAt(0).serverOpen();
    wsAt(0).serverPush({ type: "error", data: { code: 40101, msg: "token expired" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(1);
    expect(FakeWS.instances.length).toBe(1);
    await vi.advanceTimersByTimeAsync(999);
    expect(FakeWS.instances.length).toBe(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(FakeWS.instances.length).toBe(2);

    wsAt(1).serverOpen();
    wsAt(1).serverPush({ type: "error", data: { code: 40101, msg: "token expired" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(2000);
    expect(FakeWS.instances.length).toBe(3);

    wsAt(2).serverOpen();
    wsAt(2).serverPush({ type: "error", data: { code: 40101, msg: "token expired" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(3);
    await vi.advanceTimersByTimeAsync(4000);
    expect(FakeWS.instances.length).toBe(4);

    wsAt(3).serverOpen();
    wsAt(3).serverPush({ type: "error", data: { code: 40101, msg: "token expired" } });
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
    const socket = createTestSocket({ onError }, { onAuthFailure });
    socket.open();
    wsAt(0).serverOpen();
    wsAt(0).serverPush({ type: "error", data: { code: 40001, msg: "invalid symbol: BAD" } });
    expect(onError).toHaveBeenCalledWith({ code: 40001, msg: "invalid symbol: BAD" });
    expect(onAuthFailure).not.toHaveBeenCalled();

    wsAt(0).serverPush({ type: "error", data: { code: 40101, msg: "token expired" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(onAuthFailure).toHaveBeenCalledTimes(1);
    expect(socket.getState()).toBe("auth_expired");
  });
});

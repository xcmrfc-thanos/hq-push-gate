import { afterEach, describe, expect, it, vi } from "vitest";

type RumModule = typeof import("./rum");

async function loadRum(envEndpoint = ""): Promise<RumModule> {
  vi.resetModules();
  vi.stubEnv("VITE_RUM_ENDPOINT", envEndpoint);
  return import("./rum");
}

function sentEvents(fetchMock: ReturnType<typeof vi.fn>): Array<Record<string, unknown>> {
  return fetchMock.mock.calls
    .filter(([url]) => String(url).includes("/api/v1/rum"))
    .flatMap(([, init]) => {
      const body = (init as RequestInit | undefined)?.body;
      return typeof body === "string" ? [JSON.parse(body) as Record<string, unknown>] : [];
    });
}

describe("initRum (shared web-core)", () => {
  afterEach(() => {
    vi.unstubAllEnvs();
    vi.restoreAllMocks();
    delete (window as unknown as { fetch?: typeof fetch }).fetch;
  });

  it("未配置端点（env 与 options 均空）时为 no-op", async () => {
    const originalFetch = vi.fn();
    window.fetch = originalFetch as unknown as typeof fetch;
    const { initRum } = await loadRum();
    initRum({ appName: "pc-web" });
    expect(window.fetch).toBe(originalFetch);
    expect(originalFetch).not.toHaveBeenCalled();
  });

  it("按 appName 参数化上报，并优先使用显式 endpoint", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/v1/rum")) return new Response(null, { status: 204 });
      return new Response("{}", { status: 503 });
    });
    window.fetch = fetchMock as unknown as typeof fetch;
    vi.spyOn(performance, "now").mockReturnValue(1234);
    Object.defineProperty(document, "readyState", { value: "complete", configurable: true });

    const { initRum } = await loadRum("");
    initRum({ appName: "h5", endpoint: "/api/v1/rum" });

    let events = sentEvents(fetchMock);
    expect(events.some((e) => e.type === "page_load" && e.app === "h5")).toBe(true);
    expect(events.some((e) => e.type === "first_screen" && e.metric === "dom_content_loaded")).toBe(true);

    window.dispatchEvent(
      new ErrorEvent("error", { message: "boom", filename: "https://hq.test/app.js", lineno: 10, colno: 2 }),
    );
    const rejection = new Event("unhandledrejection") as PromiseRejectionEvent;
    Object.defineProperty(rejection, "reason", { value: new Error("rejected") });
    window.dispatchEvent(rejection);
    await window.fetch("/api/v1/quote/snapshot?market=A_SHARE&symbols=600519");

    events = sentEvents(fetchMock);
    expect(events.some((e) => e.type === "js_error" && e.message === "boom" && e.app === "h5")).toBe(true);
    expect(events.some((e) => e.type === "unhandledrejection" && e.message === "rejected")).toBe(true);
    expect(events.find((e) => e.type === "api_failure")).toMatchObject({
      app: "h5",
      method: "GET",
      endpoint: "/api/v1/quote/snapshot",
      status: 503,
      status_class: "5xx",
    });
  });

  it("缺省从 VITE_RUM_ENDPOINT 读取端点", async () => {
    const fetchMock = vi.fn(async () => new Response(null, { status: 204 }));
    window.fetch = fetchMock as unknown as typeof fetch;
    Object.defineProperty(document, "readyState", { value: "complete", configurable: true });

    const { initRum } = await loadRum("/api/v1/rum");
    initRum({ appName: "pc-web" });
    const events = sentEvents(fetchMock);
    expect(events.some((e) => e.type === "page_load" && e.app === "pc-web")).toBe(true);
  });

  it("不递归上报 RUM 端点自身请求", async () => {
    const fetchMock = vi.fn(async () => new Response(null, { status: 500 }));
    window.fetch = fetchMock as unknown as typeof fetch;
    Object.defineProperty(document, "readyState", { value: "complete", configurable: true });
    const { initRum } = await loadRum("");
    initRum({ appName: "pc-web", endpoint: "http://localhost:23043/api/v1/rum" });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(sentEvents(fetchMock).some((e) => e.type === "api_failure")).toBe(false);
  });

  it("LCP 刷新后断开 paintObserver / lcpObserver 并移除 visibilitychange 监听", async () => {
    const fetchMock = vi.fn(async () => new Response(null, { status: 204 }));
    window.fetch = fetchMock as unknown as typeof fetch;
    Object.defineProperty(document, "readyState", { value: "complete", configurable: true });

    const observers: Array<{
      cb: (list: { getEntries: () => Array<{ name: string; startTime: number }> }) => void;
      disconnect: ReturnType<typeof vi.fn>;
    }> = [];
    const OriginalPO = globalThis.PerformanceObserver;
    class FakePO {
      readonly disconnect = vi.fn();
      constructor(cb: (list: { getEntries: () => Array<{ name: string; startTime: number }> }) => void) {
        observers.push({ cb, disconnect: this.disconnect });
      }
      observe() {}
    }
    globalThis.PerformanceObserver = FakePO as unknown as typeof PerformanceObserver;
    const removeSpy = vi.spyOn(document, "removeEventListener");

    try {
      const { initRum } = await loadRum("");
      initRum({ appName: "pc-web", endpoint: "/api/v1/rum" });
      expect(observers.length).toBe(2);
      // 触发 LCP 记录
      observers[1]?.cb({ getEntries: () => [{ name: "", startTime: 420 }] });
      Object.defineProperty(document, "visibilityState", { value: "hidden", configurable: true });
      document.dispatchEvent(new Event("visibilitychange"));

      expect(observers[0]?.disconnect).toHaveBeenCalledTimes(1);
      expect(observers[1]?.disconnect).toHaveBeenCalledTimes(1);
      expect(removeSpy).toHaveBeenCalledWith("visibilitychange", expect.any(Function));
      expect(sentEvents(fetchMock).some((e) => e.type === "first_screen" && e.metric === "lcp")).toBe(true);
    } finally {
      globalThis.PerformanceObserver = OriginalPO;
      Object.defineProperty(document, "visibilityState", { value: "visible", configurable: true });
    }
  });

  it("ApiClient 自动换发恢复的 401 不上报为 api_failure；普通 401 与未恢复 401 正常上报", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
      if (url.includes("/api/v1/rum")) return new Response(null, { status: 204 });
      if (url.includes("/api/v1/auth/refresh")) {
        return new Response(JSON.stringify({ code: 0, msg: "ok", data: { access_token: "a2", refresh_token: "r2" } }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/api/v1/rules")) {
        const authHeader = input instanceof Request ? input.headers.get("Authorization") : null;
        if (authHeader === "Bearer a2") {
          return new Response(JSON.stringify({ code: 0, msg: "ok", data: [] }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
        return new Response(JSON.stringify({ code: 40101, msg: "expired" }), {
          status: 401,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ code: 40101, msg: "unauthorized" }), {
        status: 401,
        headers: { "Content-Type": "application/json" },
      });
    });
    window.fetch = fetchMock as unknown as typeof fetch;
    Object.defineProperty(document, "readyState", { value: "complete", configurable: true });

    const { initRum } = await loadRum("");
    const { createSessionStore } = await import("./session");
    const { createWebApi } = await import("./api");

    initRum({ appName: "pc-web", endpoint: "/api/v1/rum" });
    const session = createSessionStore("test-rum-refresh-401");
    session.getState().setSession({ userId: "u1", accessToken: "a1", refreshToken: "r1" });
    const api = createWebApi(session, "http://api.test");

    // 首次 401 自动换发并重放成功：不应产生 api_failure
    await expect(api.listRules()).resolves.toEqual([]);
    expect(sentEvents(fetchMock).filter((e) => e.type === "api_failure")).toEqual([]);

    // 匿名接口 401 或裸 fetch 401：应正常上报 api_failure
    await window.fetch("/api/v1/direct-401");
    const failures = sentEvents(fetchMock).filter((e) => e.type === "api_failure");
    expect(failures).toHaveLength(1);
    expect(failures[0]).toMatchObject({ endpoint: "/api/v1/direct-401", status: 401, status_class: "4xx" });

    // refreshToken 为空导致 401 未恢复：由 createWebApi 补报 api_failure
    session.getState().setSession({ userId: "u1", accessToken: "expired", refreshToken: "" });
    await expect(api.listRules()).rejects.toThrow();
    const afterUnrecovered = sentEvents(fetchMock).filter((e) => e.type === "api_failure");
    expect(afterUnrecovered.some((e) => e.endpoint === "/api/v1/rules" && e.status === 401)).toBe(true);
  });
});

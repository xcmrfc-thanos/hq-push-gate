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
});

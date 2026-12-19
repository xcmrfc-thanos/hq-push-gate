import { afterEach, describe, expect, it, vi } from "vitest";

type RumModule = typeof import("./rum");

async function loadRum(envEndpoint?: string): Promise<RumModule> {
  vi.resetModules();
  if (envEndpoint === undefined) {
    vi.stubEnv("VITE_RUM_ENDPOINT", "");
  } else {
    vi.stubEnv("VITE_RUM_ENDPOINT", envEndpoint);
  }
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

describe("initRum", () => {
  afterEach(() => {
    vi.unstubAllEnvs();
    vi.restoreAllMocks();
    delete (window as unknown as { fetch?: typeof fetch }).fetch;
  });

  it("is a no-op when VITE_RUM_ENDPOINT is unset", async () => {
    const originalFetch = vi.fn();
    window.fetch = originalFetch as unknown as typeof fetch;
    const { initRum } = await loadRum();
    initRum();
    expect(window.fetch).toBe(originalFetch);
    expect(originalFetch).not.toHaveBeenCalled();
  });

  it("reports page load, first screen, js errors and fetch failures", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/v1/rum")) {
        return new Response(null, { status: 204 });
      }
      return new Response("{}", { status: 503 });
    });
    window.fetch = fetchMock as unknown as typeof fetch;
    vi.spyOn(performance, "now").mockReturnValue(1234);
    Object.defineProperty(document, "readyState", { value: "complete", configurable: true });

    const { initRum } = await loadRum("/api/v1/rum");
    initRum();

    // page_load + dom_content_loaded 首屏兜底
    let events = sentEvents(fetchMock);
    expect(events.some((e) => e.type === "page_load" && e.app === "pc-web")).toBe(true);
    expect(events.some((e) => e.type === "first_screen" && e.metric === "dom_content_loaded")).toBe(true);

    // window error → js_error
    window.dispatchEvent(
      new ErrorEvent("error", { message: "boom", filename: "https://hq.test/app.js", lineno: 10, colno: 2 }),
    );
    // unhandled rejection
    const rejection = new Event("unhandledrejection") as PromiseRejectionEvent;
    Object.defineProperty(rejection, "reason", { value: new Error("rejected") });
    window.dispatchEvent(rejection);

    // 业务 fetch 失败（HTTP 503）
    await window.fetch("/api/v1/quote/snapshot?market=A_SHARE&symbols=600519");

    events = sentEvents(fetchMock);
    expect(events.some((e) => e.type === "js_error" && e.message === "boom")).toBe(true);
    expect(events.some((e) => e.type === "unhandledrejection" && e.message === "rejected")).toBe(true);
    const apiFailure = events.find((e) => e.type === "api_failure");
    expect(apiFailure).toMatchObject({
      app: "pc-web",
      method: "GET",
      endpoint: "/api/v1/quote/snapshot",
      status: 503,
      status_class: "5xx",
    });
  });

  it("does not recursively report the RUM endpoint request", async () => {
    const fetchMock = vi.fn(async () => new Response(null, { status: 500 }));
    window.fetch = fetchMock as unknown as typeof fetch;
    Object.defineProperty(document, "readyState", { value: "complete", configurable: true });
    const { initRum } = await loadRum("http://localhost:23043/api/v1/rum");
    initRum();
    // 所有 RUM 上报自身返回 500 也不得再触发 api_failure
    await new Promise((resolve) => setTimeout(resolve, 0));
    const events = sentEvents(fetchMock);
    expect(events.some((e) => e.type === "api_failure")).toBe(false);
  });
});

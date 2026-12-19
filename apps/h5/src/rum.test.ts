import { afterEach, describe, expect, it, vi } from "vitest";

async function loadRum(envEndpoint?: string): Promise<typeof import("./rum")> {
  vi.resetModules();
  vi.stubEnv("VITE_RUM_ENDPOINT", envEndpoint ?? "");
  return import("./rum");
}

describe("h5 initRum", () => {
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

  it("reports h5 events to configured endpoint", async () => {
    const fetchMock = vi.fn(
      async (_input: RequestInfo | URL, _init?: RequestInit) => new Response("{}", { status: 500 }),
    );
    window.fetch = fetchMock as unknown as typeof fetch;
    vi.spyOn(performance, "now").mockReturnValue(600);
    Object.defineProperty(document, "readyState", { value: "complete", configurable: true });
    const { initRum } = await loadRum("/api/v1/rum");
    initRum();

    await window.fetch("/api/v1/quote/snapshot");
    window.dispatchEvent(
      new ErrorEvent("error", { message: "h5 crash", filename: "https://m.hq.test/app.js", lineno: 1, colno: 1 }),
    );

    const events = fetchMock.mock.calls
      .filter(([url]) => String(url).includes("/api/v1/rum"))
      .flatMap(([, init]) => {
        const body = (init as RequestInit | undefined)?.body;
        return typeof body === "string" ? [JSON.parse(body) as Record<string, unknown>] : [];
      });
    expect(events.some((e) => e.type === "page_load" && e.app === "h5")).toBe(true);
    expect(events.some((e) => e.type === "js_error" && e.message === "h5 crash")).toBe(true);
    const apiFailure = events.find((e) => e.type === "api_failure");
    expect(apiFailure).toMatchObject({ app: "h5", status: 500, status_class: "5xx" });
  });
});

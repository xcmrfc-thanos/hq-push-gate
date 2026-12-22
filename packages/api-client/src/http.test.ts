import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, NON_ENVELOPE_CODE } from "./envelope";
import { ApiClient, type AuthHandlers } from "./http";

const BASE = "http://api.test";

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function makeAuth(initial = { access: "a1", refresh: "r1" }) {
  const state = { ...initial };
  const auth: AuthHandlers & { state: typeof state } = {
    state,
    getAccessToken: () => state.access,
    getRefreshToken: () => state.refresh,
    onTokensRefreshed: vi.fn(({ accessToken, refreshToken }) => {
      state.access = accessToken;
      if (refreshToken) state.refresh = refreshToken;
    }),
    onUnauthorized: vi.fn(),
  };
  return auth;
}

afterEach(() => vi.restoreAllMocks());

describe("ApiClient", () => {
  it("从会话钩子注入 Bearer token 并解出 data", async () => {
    const fetchMock = vi.fn(async (_req: Request) =>
      json({ code: 0, msg: "ok", data: [{ id: "01900000-0000-7000-8000-000000000001" }] }),
    );
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });

    await expect(api.listRules()).resolves.toEqual([{ id: "01900000-0000-7000-8000-000000000001" }]);
    const req = fetchMock.mock.calls[0][0];
    expect(req.url).toBe(`${BASE}/api/v1/rules`);
    expect(req.headers.get("Authorization")).toBe("Bearer a1");
  });

  it("登录为匿名请求：不带 token，失败不触发换发", async () => {
    const auth = makeAuth();
    const fetchMock = vi.fn(async (_req: Request) => json({ code: 40101, msg: "bad credentials" }, 401));
    const api = new ApiClient({ baseUrl: BASE, auth, fetch: fetchMock as typeof fetch });

    await expect(api.login("u", "p")).rejects.toMatchObject({ code: 40101, status: 401 });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock.mock.calls[0][0].headers.get("Authorization")).toBeNull();
    expect(auth.onUnauthorized).not.toHaveBeenCalled();
  });

  it("401 时单飞换发，并发请求只打一次 refresh，各自重放一次", async () => {
    const auth = makeAuth();
    let refreshCalls = 0;
    const fetchMock = vi.fn(async (req: Request) => {
      if (req.url.endsWith("/api/v1/auth/refresh")) {
        refreshCalls++;
        expect(await req.json()).toEqual({ refresh_token: "r1" });
        return json({ code: 0, msg: "ok", data: { access_token: "a2", refresh_token: "r2" } });
      }
      const token = req.headers.get("Authorization");
      return token === "Bearer a2"
        ? json({ code: 0, msg: "ok", data: [] })
        : json({ code: 40101, msg: "expired" }, 401);
    });
    const api = new ApiClient({ baseUrl: BASE, auth, fetch: fetchMock as typeof fetch });

    await expect(Promise.all([api.listRules(), api.pullAlerts()])).resolves.toEqual([[], []]);
    expect(refreshCalls).toBe(1);
    expect(auth.state).toEqual({ access: "a2", refresh: "r2" });
    expect(auth.onUnauthorized).not.toHaveBeenCalled();
  });

  it("refresh 失败：通知登出并抛 ApiError，不会无限换发", async () => {
    const auth = makeAuth();
    const fetchMock = vi.fn(async (_req: Request) => json({ code: 40101, msg: "invalid" }, 401));
    const api = new ApiClient({ baseUrl: BASE, auth, fetch: fetchMock as typeof fetch });

    await expect(api.listRules()).rejects.toBeInstanceOf(ApiError);
    expect(fetchMock).toHaveBeenCalledTimes(2); // 原请求 + 一次 refresh
    expect(auth.onUnauthorized).toHaveBeenCalledTimes(1);
  });

  it("网关非信封 401（APISIX jwt-auth）同样触发换发", async () => {
    const auth = makeAuth({ access: "a1", refresh: "" });
    const fetchMock = vi.fn(async (_req: Request) => json({ message: "Missing JWT token in request" }, 401));
    const api = new ApiClient({ baseUrl: BASE, auth, fetch: fetchMock as typeof fetch });

    await expect(api.listRules()).rejects.toMatchObject({
      status: 401,
      code: NON_ENVELOPE_CODE,
      message: "Missing JWT token in request",
    });
    expect(auth.onUnauthorized).toHaveBeenCalledTimes(1);
  });

  it("非 JSON 响应（如网关 502 HTML）归一为 ApiError 而非 SyntaxError", async () => {
    const fetchMock = vi.fn(async () => new Response("<html>bad gateway</html>", { status: 502 }));
    const api = new ApiClient({ baseUrl: BASE, fetch: fetchMock as typeof fetch });

    await expect(api.aiMeta()).rejects.toMatchObject({ status: 502, code: NON_ENVELOPE_CODE, message: "HTTP 502" });
  });

  it("wsTicket 调用 POST /api/v1/auth/ws-ticket 并携带 Bearer", async () => {
    const fetchMock = vi.fn(async (_req: Request) =>
      json({ code: 0, msg: "ok", data: { ticket: "tk_123", expires_in: 60 } }),
    );
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });

    await expect(api.wsTicket()).resolves.toEqual({ ticket: "tk_123", expires_in: 60 });
    const req = fetchMock.mock.calls[0][0];
    expect(req.method).toBe("POST");
    expect(req.url).toBe(`${BASE}/api/v1/auth/ws-ticket`);
    expect(req.headers.get("Authorization")).toBe("Bearer a1");
  });

  it("getPlan 读取 /api/v1/me/plan 并保留既有字段", async () => {
    const plan = {
      userId: "u1",
      planType: "vip",
      channelDefault: "feishu",
      feishuWebhook: "https://open.feishu.cn/***",
      dingtalkWebhook: null,
    };
    const fetchMock = vi.fn(async (_req: Request) => json({ code: 0, msg: "ok", data: plan }));
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });

    await expect(api.getPlan()).resolves.toEqual(plan);
    expect(fetchMock.mock.calls[0][0].url).toBe(`${BASE}/api/v1/me/plan`);
  });
});

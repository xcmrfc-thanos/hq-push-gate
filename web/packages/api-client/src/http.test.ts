import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, NON_ENVELOPE_CODE } from "./envelope";
import { ApiClient, type AuthHandlers, isAutoRefreshableRequest } from "./http";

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

function reqAt(mock: ReturnType<typeof vi.fn>, idx: number): Request {
  const call = mock.mock.calls[idx];
  const req = call?.[0] as Request | undefined;
  if (!req) throw new Error(`fetchMock call[${idx}] missing`);
  return req;
}

afterEach(() => vi.restoreAllMocks());

describe("ApiClient", () => {
  it("从会话钩子注入 Bearer token 并解出 data", async () => {
    const fetchMock = vi.fn(async (_req: Request) =>
      json({ code: 0, msg: "ok", data: [{ id: "01900000-0000-7000-8000-000000000001" }] }),
    );
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });

    await expect(api.listRules()).resolves.toEqual([{ id: "01900000-0000-7000-8000-000000000001" }]);
    const req = reqAt(fetchMock, 0);
    expect(req.url).toBe(`${BASE}/api/v1/rules`);
    expect(req.headers.get("Authorization")).toBe("Bearer a1");
  });

  it("登录为匿名请求：不带 token，失败不触发换发", async () => {
    const auth = makeAuth();
    const fetchMock = vi.fn(async (_req: Request) => json({ code: 40101, msg: "bad credentials" }, 401));
    const api = new ApiClient({ baseUrl: BASE, auth, fetch: fetchMock as typeof fetch });

    await expect(api.login("u", "p")).rejects.toMatchObject({ code: 40101, status: 401 });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(reqAt(fetchMock, 0).headers.get("Authorization")).toBeNull();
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
    expect(fetchMock).toHaveBeenCalledTimes(2);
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
    const req = reqAt(fetchMock, 0);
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
    expect(reqAt(fetchMock, 0).url).toBe(`${BASE}/api/v1/me/plan`);
  });

  it("login / register 可选 captchaToken 序列化为 captcha_token", async () => {
    const bodies: unknown[] = [];
    const fetchMock = vi.fn(async (req: Request) => {
      const text = await req.text();
      bodies.push(text ? JSON.parse(text) : undefined);
      return json({ code: 0, msg: "ok", data: { user_id: "u1", access_token: "a1", refresh_token: "r1" } });
    });
    const api = new ApiClient({ baseUrl: BASE, fetch: fetchMock as typeof fetch });

    await api.login("u", "p", "cap-login");
    await api.register("u2", "p2", "cap-register");
    await api.login("u3", "p3");

    expect(reqAt(fetchMock, 0).url).toBe(`${BASE}/api/v1/auth/login`);
    expect(reqAt(fetchMock, 1).url).toBe(`${BASE}/api/v1/auth/register`);
    expect(bodies).toEqual([
      { username: "u", password: "p", captcha_token: "cap-login" },
      { username: "u2", password: "p2", captcha_token: "cap-register" },
      { username: "u3", password: "p3" },
    ]);
  });

  it("logout 携带当前 Bearer 与 refresh_token，401 时不触发 token 换发或 onUnauthorized", async () => {
    const bodies: unknown[] = [];
    const fetchMock = vi.fn(async (req: Request) => {
      bodies.push(await req.json());
      return json({ code: 0, msg: "ok", data: { logged_out: true } });
    });
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });

    await expect(api.logout()).resolves.toEqual({ logged_out: true });
    const req = reqAt(fetchMock, 0);
    expect(req.method).toBe("POST");
    expect(req.url).toBe(`${BASE}/api/v1/auth/logout`);
    expect(req.headers.get("Authorization")).toBe("Bearer a1");
    expect(bodies).toEqual([{ refresh_token: "r1" }]);

    // 401 场景：不刷新 token、不回调 onUnauthorized
    const auth = makeAuth();
    const expiredFetch = vi.fn(async (_req: Request) => json({ code: 40101, msg: "expired" }, 401));
    const expiredApi = new ApiClient({ baseUrl: BASE, auth, fetch: expiredFetch as typeof fetch });
    await expect(expiredApi.logout()).rejects.toMatchObject({ status: 401, code: 40101 });
    expect(expiredFetch).toHaveBeenCalledTimes(1);
    expect(auth.onUnauthorized).not.toHaveBeenCalled();
  });

  it("个人中心 API：bindEmail / bindPhone / exportMyData / deleteAccount", async () => {
    const bodies: unknown[] = [];
    const fetchMock = vi.fn(async (req: Request) => {
      const text = await req.text();
      bodies.push(text ? JSON.parse(text) : undefined);
      return json({ code: 0, msg: "ok", data: { deleted: true } });
    });
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });

    await api.bindEmail("a@b.com");
    await api.bindPhone("13800138000");
    await api.exportMyData();
    await api.deleteAccount("pw");

    expect(reqAt(fetchMock, 0).method).toBe("PUT");
    expect(reqAt(fetchMock, 0).url).toBe(`${BASE}/api/v1/me/bindings/email`);
    expect(reqAt(fetchMock, 1).method).toBe("PUT");
    expect(reqAt(fetchMock, 1).url).toBe(`${BASE}/api/v1/me/bindings/phone`);
    expect(reqAt(fetchMock, 2).method).toBe("GET");
    expect(reqAt(fetchMock, 2).url).toBe(`${BASE}/api/v1/me/export`);
    expect(reqAt(fetchMock, 3).method).toBe("DELETE");
    expect(reqAt(fetchMock, 3).url).toBe(`${BASE}/api/v1/me/account`);
    expect(reqAt(fetchMock, 3).headers.get("Authorization")).toBe("Bearer a1");
    expect(bodies).toEqual([{ email: "a@b.com" }, { phone: "13800138000" }, undefined, { password: "pw" }]);
  });

  it("updateRadar 走 PUT /api/v1/radars/{id}", async () => {
    const radar = { id: "r1", name: "n" };
    const bodies: unknown[] = [];
    const fetchMock = vi.fn(async (req: Request) => {
      bodies.push(await req.json());
      return json({ code: 0, msg: "ok", data: radar });
    });
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });
    const body = { name: "n", market: "A_SHARE", condition: { type: "PCT_CHANGE", threshold: 5 } };

    await expect(api.updateRadar("r1", body)).resolves.toEqual(radar);
    const req = reqAt(fetchMock, 0);
    expect(req.method).toBe("PUT");
    expect(req.url).toBe(`${BASE}/api/v1/radars/r1`);
    expect(bodies).toEqual([body]);
  });

  it("searchQuotes 走 GET /api/v1/quote/search 并可选带 market", async () => {
    const items = [{ market: "A_SHARE", symbol: "600519", name: "贵州茅台" }];
    const fetchMock = vi.fn(async (_req: Request) => json({ code: 0, msg: "ok", data: items }));
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });

    await expect(api.searchQuotes("茅台")).resolves.toEqual(items);
    await api.searchQuotes("600519", "A_SHARE");

    expect(reqAt(fetchMock, 0).url).toBe(`${BASE}/api/v1/quote/search?keyword=${encodeURIComponent("茅台")}`);
    expect(reqAt(fetchMock, 1).url).toBe(`${BASE}/api/v1/quote/search?keyword=600519&market=A_SHARE`);
  });

  it("updateHookEndpoint 透传 clearSecret", async () => {
    const view = {
      id: "e1",
      name: "n",
      endpointType: "webhook",
      url: "https://x",
      secretMasked: "",
      templateBody: "",
      tradingHoursOnly: true,
      enabled: true,
    };
    const bodies: unknown[] = [];
    const fetchMock = vi.fn(async (req: Request) => {
      bodies.push(await req.json());
      return json({ code: 0, msg: "ok", data: view });
    });
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });
    const input = { name: "n", endpointType: "webhook" as const, url: "https://x", clearSecret: true };

    await expect(api.updateHookEndpoint("e1", input)).resolves.toEqual(view);

    const req = reqAt(fetchMock, 0);
    expect(req.method).toBe("PUT");
    expect(req.url).toBe(`${BASE}/api/v1/hooks/endpoints/e1`);
    expect(bodies).toEqual([input]);
  });

  it("v3 端点：preview-frequency / aiChat / dry-run / batch-status / preview-template", async () => {
    const urls: string[] = [];
    const bodies: unknown[] = [];
    const fetchMock = vi.fn(async (req: Request) => {
      urls.push(req.url);
      const text = await req.text();
      bodies.push(text ? JSON.parse(text) : undefined);
      if (req.url.endsWith("/api/v1/ai/preview-frequency")) {
        return json({
          code: 0,
          msg: "ok",
          data: { days: 30, avg_daily: 12.5, max_daily: 40, min_daily: 1, recent: [{ date: "2026-01-01", hits: 3 }] },
        });
      }
      if (req.url.endsWith("/api/v1/rules/dry-run")) {
        return json({
          code: 0,
          msg: "ok",
          data: {
            matched: true,
            currentPrice: 10,
            currentPct: 3,
            currentVolume: 100,
            currentAmount: 1000,
            reason: "命中",
          },
        });
      }
      if (req.url.endsWith("/api/v1/hooks/endpoints/preview-template")) {
        return json({ code: 0, msg: "ok", data: { rendered: "hello 600519", sample: { symbol: "600519" } } });
      }
      return json({ code: 0, msg: "ok", data: { updated: 2 } });
    });
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });

    const freqInput = { condition: { type: "PCT_CHANGE", threshold: 5 }, market: "A_SHARE", days: 30 };
    await expect(api.aiPreviewFrequency(freqInput)).resolves.toMatchObject({ avg_daily: 12.5, days: 30 });
    const prevSummary = { total: 1, avg_pct: 3.25, symbols: [{ symbol: "600519", name: "贵州茅台", pct: 3.25 }] };
    await api.aiChat({ q: "继续", prev_summary: prevSummary, limit: 20 });
    const dryInput = {
      market: "A_SHARE",
      symbol: "600000",
      ruleType: "PRICE_ABOVE",
      condition: '{"threshold":10}',
    };
    await expect(api.dryRunRule(dryInput)).resolves.toMatchObject({ matched: true });
    await expect(api.batchToggleRules(["r1", "r2"], 1)).resolves.toEqual({ updated: 2 });
    const previewInput = { endpointType: "feishu" as const, templateBody: "hello {{symbol}}" };
    await expect(api.previewWebhookTemplate(previewInput)).resolves.toEqual({
      rendered: "hello 600519",
      sample: { symbol: "600519" },
    });

    expect(urls).toEqual([
      `${BASE}/api/v1/ai/preview-frequency`,
      `${BASE}/api/v1/ai/chat`,
      `${BASE}/api/v1/rules/dry-run`,
      `${BASE}/api/v1/rules/batch-status`,
      `${BASE}/api/v1/hooks/endpoints/preview-template`,
    ]);
    expect(bodies[0]).toEqual(freqInput);
    expect(bodies[1]).toEqual({ q: "继续", prev_summary: prevSummary, limit: 20 });
    expect(bodies[2]).toEqual(dryInput);
    expect(bodies[3]).toEqual({ ids: ["r1", "r2"], status: 1 });
    expect(bodies[4]).toEqual(previewInput);
    expect(fetchMock.mock.calls.every((_, i) => reqAt(fetchMock, i).method === "POST")).toBe(true);
  });

  it("aiPreviewFrequency 透传 AbortSignal", async () => {
    const ac = new AbortController();
    const fetchMock = vi.fn(async (req: Request) => {
      if (req.signal.aborted) throw new DOMException("aborted", "AbortError");
      return json({ code: 0, msg: "ok", data: { days: 10, avg_daily: 1, max_daily: 2, min_daily: 0, recent: [] } });
    });
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });
    ac.abort();
    await expect(
      api.aiPreviewFrequency({ condition: { type: "PCT_CHANGE", threshold: 3 } }, { signal: ac.signal }),
    ).rejects.toThrow();
    expect(reqAt(fetchMock, 0).signal.aborted).toBe(true);
  });

  it("评分端点：getSymbolScore / batchSymbolScores / aiGetSymbolScore", async () => {
    const score = {
      market: "A_SHARE",
      symbol: "600519",
      trade_date: "2026-04-01",
      total_score: 78.5,
      fundamental_score: 82,
      capital_score: 75,
      news_score: 76,
      behavior_score: 81,
    };
    const urls: string[] = [];
    const methods: string[] = [];
    const bodies: unknown[] = [];
    const fetchMock = vi.fn(async (req: Request) => {
      urls.push(req.url);
      methods.push(req.method);
      const text = await req.text();
      bodies.push(text ? JSON.parse(text) : undefined);
      if (req.url.endsWith("/api/v1/scores/batch")) return json({ code: 0, msg: "ok", data: [score] });
      return json({ code: 0, msg: "ok", data: score });
    });
    const api = new ApiClient({ baseUrl: BASE, auth: makeAuth(), fetch: fetchMock as typeof fetch });

    await expect(api.getSymbolScore("A_SHARE", "600519")).resolves.toEqual(score);
    await expect(api.getSymbolScore("A_SHARE", "600519", 30)).resolves.toEqual(score);
    await expect(api.batchSymbolScores("A_SHARE", ["600519", "000001"])).resolves.toEqual([score]);
    await expect(api.aiGetSymbolScore("A_SHARE", "600519", 14)).resolves.toEqual(score);

    expect(urls).toEqual([
      `${BASE}/api/v1/scores/A_SHARE/600519`,
      `${BASE}/api/v1/scores/A_SHARE/600519?days=30`,
      `${BASE}/api/v1/scores/batch`,
      `${BASE}/api/v1/ai/scores/A_SHARE/600519?days=14`,
    ]);
    expect(methods).toEqual(["GET", "GET", "POST", "GET"]);
    expect(bodies[2]).toEqual({ market: "A_SHARE", symbols: ["600519", "000001"] });
  });

  it("401 自动换发标记 isAutoRefreshableRequest 并按结果回调 onRefreshed401 / onUnrecovered401", async () => {
    const auth = makeAuth();
    const onRefreshed401 = vi.fn();
    const onUnrecovered401 = vi.fn();
    const seenFlags: Array<{ url: string; refreshable: boolean }> = [];
    const fetchMock = vi.fn(async (req: Request) => {
      seenFlags.push({ url: req.url, refreshable: isAutoRefreshableRequest(req) });
      if (req.url.endsWith("/api/v1/auth/refresh")) {
        return json({ code: 0, msg: "ok", data: { access_token: "a2", refresh_token: "r2" } });
      }
      return req.headers.get("Authorization") === "Bearer a2"
        ? json({ code: 0, msg: "ok", data: [] })
        : json({ code: 40101, msg: "expired" }, 401);
    });
    const api = new ApiClient({
      baseUrl: BASE,
      auth,
      fetch: fetchMock as typeof fetch,
      onRefreshed401,
      onUnrecovered401,
    });

    await expect(api.listRules()).resolves.toEqual([]);
    expect(seenFlags).toEqual([
      { url: `${BASE}/api/v1/rules`, refreshable: true },
      { url: `${BASE}/api/v1/auth/refresh`, refreshable: false },
      { url: `${BASE}/api/v1/rules`, refreshable: false },
    ]);
    expect(onRefreshed401).toHaveBeenCalledWith({ method: "GET", path: "/api/v1/rules" });
    expect(onUnrecovered401).not.toHaveBeenCalled();

    // refresh 失败时触发 onUnrecovered401
    const failFetch = vi.fn(async () => json({ code: 40101, msg: "expired" }, 401));
    const failApi = new ApiClient({
      baseUrl: BASE,
      auth: makeAuth({ access: "a1", refresh: "" }),
      fetch: failFetch as typeof fetch,
      onUnrecovered401,
    });
    await expect(failApi.listRules()).rejects.toBeInstanceOf(ApiError);
    expect(onUnrecovered401).toHaveBeenCalledWith({ method: "GET", path: "/api/v1/rules", status: 401 });
  });
});

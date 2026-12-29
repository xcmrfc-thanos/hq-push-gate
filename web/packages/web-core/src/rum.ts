/**
 * 轻量前端 RUM（Real User Monitoring）：零依赖、默认关闭。
 * 通过环境变量 VITE_RUM_ENDPOINT 或显式 endpoint 参数启用（例如 /api/v1/rum）；
 * 未设置时 initRum() 立即返回、不注册任何监听、不改写 fetch。
 *
 * 上报事件（POST JSON 单条）：
 * - page_load：页面加载完成耗时（performance.now）
 * - first_screen：fp / fcp / lcp / dom_content_loaded 里程碑耗时
 * - js_error / unhandledrejection：window 错误与未处理 Promise rejection
 * - api_failure：fetch 网络失败或 HTTP >= 400（不包含 RUM 上报自身请求）
 */

import { isAutoRefreshableRequest } from "@hq/api-client";

export type RumAppName = "pc-web" | "h5";
export type RumEventType = "page_load" | "first_screen" | "js_error" | "unhandledrejection" | "api_failure";

export interface RumEvent {
  app: string;
  type: RumEventType;
  ts: number;
  path?: string;
  metric?: string;
  duration_ms?: number;
  message?: string;
  source?: string;
  line?: number;
  col?: number;
  method?: string;
  endpoint?: string;
  status?: number;
  status_class?: string;
}

export interface RumOptions {
  /** 端标识，写入每条事件的 app 字段 */
  appName: RumAppName;
  /** 上报端点；缺省读取 VITE_RUM_ENDPOINT */
  endpoint?: string;
}

const MAX_MESSAGE = 500;
const MAX_PATH = 256;

let started = false;
let app = "";
let endpoint = "";
let endpointPath = "/api/v1/rum";
let nativeFetch: typeof fetch | undefined;
let fetchPatched = false;

function getNativeFetch(): typeof fetch | undefined {
  if (!nativeFetch) {
    if (typeof window !== "undefined" && typeof window.fetch === "function") {
      nativeFetch = window.fetch.bind(window);
    } else if (typeof globalThis.fetch === "function") {
      nativeFetch = globalThis.fetch.bind(globalThis);
    }
  }
  return nativeFetch;
}

function cleanPath(raw: string): string {
  try {
    const url = new URL(raw, location.href);
    return url.pathname.slice(0, MAX_PATH) || "/";
  } catch {
    return raw.split("?")[0]?.slice(0, MAX_PATH) || "/";
  }
}

function clip(value: string, max: number): string {
  const text = value.trim();
  return text.length > max ? text.slice(0, max) : text;
}

function toMessage(reason: unknown): string {
  if (reason instanceof Error) return reason.message || reason.name;
  if (typeof reason === "string") return reason;
  if (reason === null || reason === undefined) return String(reason);
  try {
    return JSON.stringify(reason);
  } catch {
    return "unserializable rejection";
  }
}

function statusClass(status: number): string {
  if (status <= 0) return "network";
  if (status >= 500) return "5xx";
  if (status >= 400) return "4xx";
  if (status >= 300) return "3xx";
  if (status >= 200) return "2xx";
  return "other";
}

function isRumEndpoint(rawUrl: string): boolean {
  try {
    return new URL(rawUrl, location.href).pathname === endpointPath;
  } catch {
    return false;
  }
}

function send(event: RumEvent): void {
  if (!endpoint) return;
  const payload = JSON.stringify(event);
  if (typeof navigator !== "undefined" && typeof navigator.sendBeacon === "function") {
    try {
      const blob = new Blob([payload], { type: "application/json" });
      if (navigator.sendBeacon(endpoint, blob)) return;
    } catch {
      // sendBeacon 失败时回落到 fetch keepalive
    }
  }
  const rawFetch = getNativeFetch();
  if (!rawFetch) return;
  try {
    void rawFetch(endpoint, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: payload,
      keepalive: true,
      credentials: "omit",
    }).catch(() => {
      // 遥测失败静默忽略，绝不影响业务请求
    });
  } catch {
    // ignore
  }
}

function report(partial: Omit<RumEvent, "app" | "ts">): void {
  send({ app, ts: Date.now(), ...partial });
}

function reportFirstScreen(metric: string, durationMs: number): void {
  if (!Number.isFinite(durationMs) || durationMs < 0 || durationMs > 600_000) return;
  report({
    type: "first_screen",
    metric,
    duration_ms: Math.round(durationMs),
    path: cleanPath(location.href),
  });
}

function reportPageLoad(): void {
  let duration = performance.now();
  try {
    const nav = performance.getEntriesByType("navigation")[0] as PerformanceNavigationTiming | undefined;
    if (nav && nav.loadEventEnd > 0) duration = nav.loadEventEnd;
  } catch {
    // 使用 performance.now 兜底
  }
  report({
    type: "page_load",
    duration_ms: Math.round(duration),
    path: cleanPath(location.href),
  });
}

function setupPerformance(): void {
  if (typeof performance === "undefined") return;

  if (document.readyState === "complete") {
    reportPageLoad();
  } else {
    window.addEventListener("load", reportPageLoad, { once: true });
  }

  const reportDomContentLoaded = () => reportFirstScreen("dom_content_loaded", performance.now());
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", reportDomContentLoaded, { once: true });
  } else {
    reportDomContentLoaded();
  }

  if (typeof PerformanceObserver === "undefined") return;

  let paintObserver: PerformanceObserver | undefined;
  try {
    let seenFp = false;
    let seenFcp = false;
    paintObserver = new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) {
        if (entry.name === "first-paint") {
          seenFp = true;
          reportFirstScreen("fp", entry.startTime);
        }
        if (entry.name === "first-contentful-paint") {
          seenFcp = true;
          reportFirstScreen("fcp", entry.startTime);
        }
      }
      if (seenFp && seenFcp) {
        paintObserver?.disconnect();
        paintObserver = undefined;
      }
    });
    paintObserver.observe({ type: "paint", buffered: true } as PerformanceObserverInit);
  } catch {
    // 浏览器不支持 paint 观察时忽略
  }

  try {
    let lastLcp = 0;
    let lcpFlushed = false;
    const lcpObserver = new PerformanceObserver((list) => {
      const entries = list.getEntries();
      const last = entries[entries.length - 1];
      if (last) lastLcp = last.startTime;
    });
    lcpObserver.observe({ type: "largest-contentful-paint", buffered: true } as PerformanceObserverInit);

    const onVisibilityChange = () => {
      if (document.visibilityState === "hidden") flushLcp();
    };
    const flushLcp = () => {
      if (lcpFlushed) return;
      lcpFlushed = true;
      if (lastLcp > 0) {
        reportFirstScreen("lcp", lastLcp);
        lastLcp = 0;
      }
      lcpObserver.disconnect();
      paintObserver?.disconnect();
      paintObserver = undefined;
      document.removeEventListener("visibilitychange", onVisibilityChange);
      window.removeEventListener("pagehide", flushLcp);
    };
    window.addEventListener("pagehide", flushLcp, { once: true });
    document.addEventListener("visibilitychange", onVisibilityChange);
  } catch {
    // 不支持 LCP 观察时忽略
  }
}

function setupErrorHandlers(): void {
  window.addEventListener("error", (event: ErrorEvent) => {
    const message = event.message || (event.error instanceof Error ? event.error.message : "unknown error");
    report({
      type: "js_error",
      path: cleanPath(location.href),
      message: clip(message, MAX_MESSAGE),
      source: event.filename ? cleanPath(event.filename) : undefined,
      line: event.lineno || undefined,
      col: event.colno || undefined,
    });
  });

  window.addEventListener("unhandledrejection", (event: PromiseRejectionEvent) => {
    report({
      type: "unhandledrejection",
      path: cleanPath(location.href),
      message: clip(toMessage(event.reason), MAX_MESSAGE),
    });
  });
}

function reportApiFailure(method: string, rawUrl: string, status: number): void {
  report({
    type: "api_failure",
    path: cleanPath(location.href),
    method: method.toUpperCase(),
    endpoint: cleanPath(rawUrl),
    status: status > 0 ? status : undefined,
    status_class: statusClass(status),
  });
}

/** 供 ApiClient 在 401 自动换发失败时补报未恢复的鉴权失败；RUM 未启用时为空操作。 */
export function reportRumApiFailure(method: string, rawUrl: string, status: number): void {
  if (!started) return;
  reportApiFailure(method, rawUrl, status);
}

function setupFetchInstrumentation(): void {
  if (typeof window === "undefined" || typeof window.fetch !== "function" || fetchPatched) return;
  const original = window.fetch.bind(window);
  fetchPatched = true;
  window.fetch = (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    if (isRumEndpoint(url)) return original(input, init);
    const method = init?.method ?? (typeof Request !== "undefined" && input instanceof Request ? input.method : "GET");
    return original(input, init).then(
      (response) => {
        if (!response.ok) {
          const skipAutoRefresh401 = response.status === 401 && isAutoRefreshableRequest(input);
          if (!skipAutoRefresh401) reportApiFailure(method, url, response.status);
        }
        return response;
      },
      (error: unknown) => {
        const aborted =
          typeof DOMException !== "undefined" && error instanceof DOMException && error.name === "AbortError";
        if (!aborted) reportApiFailure(method, url, 0);
        throw error;
      },
    );
  };
}

/** 初始化 RUM；未配置端点时为空操作（no-op）。可安全重复调用。 */
export function initRum(options: RumOptions): void {
  if (started) return;
  if (typeof window === "undefined") return;
  const rawEndpoint = String(options.endpoint ?? import.meta.env.VITE_RUM_ENDPOINT ?? "").trim();
  if (!rawEndpoint) return;

  started = true;
  app = options.appName;
  endpoint = rawEndpoint;
  try {
    endpointPath = new URL(rawEndpoint, location.href).pathname;
  } catch {
    endpointPath = "/api/v1/rum";
  }
  getNativeFetch();

  setupPerformance();
  setupErrorHandlers();
  setupFetchInstrumentation();
}

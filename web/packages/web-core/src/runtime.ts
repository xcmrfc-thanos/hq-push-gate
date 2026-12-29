// 应用级运行时工厂（PC/H5 共用）：会话 → API → 查询缓存 → 懒初始化实时层与绑定 Hooks。
import type { ApiClient, KlinePush, SocketState } from "@hq/api-client";
import type { QuotePush } from "@hq/shared";
import type { QueryClient } from "@tanstack/react-query";
import { createWebApi } from "./api";
import { createQueryClient } from "./query";
import {
  createRealtime,
  type Realtime,
  useQuote as useQuoteOf,
  useQuoteSubscription as useQuoteSubscriptionOf,
  useQuotes as useQuotesOf,
  useUnreadAlertCount as useUnreadAlertCountOf,
} from "./realtime";
import { createSessionStore, type SessionStore } from "./session";

export interface AppRuntimeOptions {
  /** localStorage 会话存储键（按端区分，如 "hq-auth" / "hq-auth-h5"） */
  storageKey: string;
  /** 本地内存保留告警条数上限（默认 500） */
  alertCap?: number;
  /** REST 基地址（默认空串走同源相对路径） */
  baseUrl?: string;
  /** WebSocket 路径（默认 "/ws"） */
  wsPath?: string;
}

export interface AppRuntime {
  session: SessionStore;
  api: ApiClient;
  queryClient: QueryClient;
  realtime: Realtime;
  subscribeKline: (symbolKey: string, period: string | number, handler: (kline: KlinePush) => void) => () => void;
  useQuoteSubscription: (keys: readonly string[]) => void;
  useQuotes: (keys: readonly string[]) => (QuotePush | undefined)[];
  useQuote: (key: string) => QuotePush | undefined;
  useUnreadAlertCount: () => number;
  useConnectionState: () => SocketState;
}

function resolveWsUrl(wsPath: string): string {
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  const normalized = wsPath.startsWith("/") ? wsPath : `/${wsPath}`;
  return `${proto}//${location.host}${normalized}`;
}

/** 创建应用级运行时单例集合；实时层懒初始化，模块加载期不读取全局 location。 */
export function createAppRuntime({
  storageKey,
  alertCap = 500,
  baseUrl = "",
  wsPath = "/ws",
}: AppRuntimeOptions): AppRuntime {
  const session = createSessionStore(storageKey);
  const api = createWebApi(session, baseUrl);
  const queryClient = createQueryClient();

  let realtimeInstance: Realtime | null = null;
  const getRealtime = (): Realtime => {
    if (!realtimeInstance) {
      realtimeInstance = createRealtime({ api, wsUrl: resolveWsUrl(wsPath), alertCap });
    }
    return realtimeInstance;
  };

  const realtime: Realtime = {
    get store() {
      return getRealtime().store;
    },
    start: () => getRealtime().start(),
    stop: () => getRealtime().stop(),
    reset: () => getRealtime().reset(),
    setToken: (token) => getRealtime().setToken(token),
    subscribe: (keys) => getRealtime().subscribe(keys),
    subscribeKline: (symbolKey, period, handler) => getRealtime().subscribeKline(symbolKey, period, handler),
    refreshSnapshots: (keys) => getRealtime().refreshSnapshots(keys),
    markRead: (deliveryIds) => getRealtime().markRead(deliveryIds),
    markAllRead: () => getRealtime().markAllRead(),
  };

  return {
    session,
    api,
    queryClient,
    realtime,
    subscribeKline: (symbolKey, period, handler) => realtime.subscribeKline(symbolKey, period, handler),
    useQuoteSubscription: (keys) => useQuoteSubscriptionOf(realtime, keys),
    useQuotes: (keys) => useQuotesOf(realtime, keys),
    useQuote: (key) => useQuoteOf(realtime, key),
    useUnreadAlertCount: () => useUnreadAlertCountOf(realtime),
    useConnectionState: () => realtime.store((s) => s.connection),
  };
}

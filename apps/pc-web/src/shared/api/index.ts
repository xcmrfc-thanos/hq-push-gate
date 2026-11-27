// 应用级单例：会话 → API → 实时层 → 查询缓存。features 只经此处取实例，不自行 new。
import {
  createQueryClient,
  createRealtime,
  createSessionStore,
  createWebApi,
  useQuote as useQuoteOf,
  useQuoteSubscription as useQuoteSubscriptionOf,
  useQuotes as useQuotesOf,
  useUnreadAlertCount as useUnreadAlertCountOf,
} from "@hq/web-core";

function wsUrl(): string {
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${location.host}/ws`;
}

export const session = createSessionStore("hq-auth");
export const api = createWebApi(session); // 同源相对路径：dev 由 vite 代理，生产由 APISIX 路由
export const queryClient = createQueryClient();
export const realtime = createRealtime({ api, wsUrl: wsUrl() });

export const useQuoteSubscription = (keys: readonly string[]) => useQuoteSubscriptionOf(realtime, keys);
export const useQuotes = (keys: readonly string[]) => useQuotesOf(realtime, keys);
export const useQuote = (key: string) => useQuoteOf(realtime, key);
export const useUnreadAlertCount = () => useUnreadAlertCountOf(realtime);
export const useConnectionState = () => realtime.store((s) => s.connection);

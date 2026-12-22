// 应用级单例：会话 → API → 实时层 → 查询缓存（与 pc 同构，均来自 @hq/web-core）。
import {
  createQueryClient,
  createRealtime,
  createSessionStore,
  createWebApi,
  useQuoteSubscription as useQuoteSubscriptionOf,
  useQuotes as useQuotesOf,
  useUnreadAlertCount as useUnreadAlertCountOf,
} from "@hq/web-core";

function wsUrl(): string {
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${location.host}/ws`;
}

export const session = createSessionStore("hq-auth-h5");
export const api = createWebApi(session);
export const queryClient = createQueryClient();
export const realtime = createRealtime({ api, wsUrl: wsUrl(), alertCap: 200 });

export const useQuoteSubscription = (keys: readonly string[]) => useQuoteSubscriptionOf(realtime, keys);
export const useQuotes = (keys: readonly string[]) => useQuotesOf(realtime, keys);
export const useUnreadAlertCount = () => useUnreadAlertCountOf(realtime);

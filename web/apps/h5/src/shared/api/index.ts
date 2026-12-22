// 应用级单例：会话 → API → 实时层 → 查询缓存（与 pc 同构，均来自 @hq/web-core）。
import {
  createQueryClient,
  createRealtime,
  createSessionStore,
  createWebApi,
  type Realtime,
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

let realtimeInstance: Realtime | null = null;

/** 懒初始化实时层：模块导入阶段不读取 location，直到真正访问实时能力时才建连配置。 */
function getRealtime(): Realtime {
  if (!realtimeInstance) {
    realtimeInstance = createRealtime({ api, wsUrl: wsUrl(), alertCap: 200 });
  }
  return realtimeInstance;
}

export const realtime: Realtime = {
  get store() {
    return getRealtime().store;
  },
  start: () => getRealtime().start(),
  stop: () => getRealtime().stop(),
  reset: () => getRealtime().reset(),
  setToken: (token) => getRealtime().setToken(token),
  subscribe: (keys) => getRealtime().subscribe(keys),
  refreshSnapshots: (keys) => getRealtime().refreshSnapshots(keys),
  markRead: (deliveryIds) => getRealtime().markRead(deliveryIds),
  markAllRead: () => getRealtime().markAllRead(),
};

export const useQuoteSubscription = (keys: readonly string[]) => useQuoteSubscriptionOf(realtime, keys);
export const useQuotes = (keys: readonly string[]) => useQuotesOf(realtime, keys);
export const useUnreadAlertCount = () => useUnreadAlertCountOf(realtime);

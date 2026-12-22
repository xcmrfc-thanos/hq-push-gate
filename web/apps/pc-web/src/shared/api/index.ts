// 应用级单例：会话 → API → 实时层 → 查询缓存。features 只经此处取实例，不自行 new。
import {
  createQueryClient,
  createRealtime,
  createSessionStore,
  createWebApi,
  type Realtime,
  useQuote as useQuoteOf,
  useQuoteSubscription as useQuoteSubscriptionOf,
  useQuotes as useQuotesOf,
  useUnreadAlertCount as useUnreadAlertCountOf,
} from "@hq/web-core";

/** 运行时懒读取 location，避免模块加载阶段访问全局对象（SSR / 测试 / 非浏览器环境）。 */
function wsUrl(): string {
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${location.host}/ws`;
}

export const session = createSessionStore("hq-auth");
export const api = createWebApi(session); // 同源相对路径：dev 由 vite 代理，生产由 APISIX 路由
export const queryClient = createQueryClient();

let realtimeInstance: Realtime | null = null;

function getRealtime(): Realtime {
  if (!realtimeInstance) {
    realtimeInstance = createRealtime({ api, wsUrl: wsUrl() });
  }
  return realtimeInstance;
}

const boundMethods = new Map<PropertyKey, unknown>();

/** 懒初始化代理：首次真正使用实时层时才读取 location 并建立 WS 实例。 */
export const realtime: Realtime = new Proxy({} as Realtime, {
  get(_target, prop) {
    const instance = getRealtime();
    const value = Reflect.get(instance, prop, instance);
    if (typeof value !== "function") return value;
    if (!boundMethods.has(prop)) boundMethods.set(prop, value.bind(instance));
    return boundMethods.get(prop);
  },
});

export const useQuoteSubscription = (keys: readonly string[]) => useQuoteSubscriptionOf(realtime, keys);
export const useQuotes = (keys: readonly string[]) => useQuotesOf(realtime, keys);
export const useQuote = (key: string) => useQuoteOf(realtime, key);
export const useUnreadAlertCount = () => useUnreadAlertCountOf(realtime);
export const useConnectionState = () => realtime.store((s) => s.connection);

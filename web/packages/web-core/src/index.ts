// @hq/web-core：pc / h5 共用的 React 侧基础设施（会话、API、查询、实时数据层）。UI 组件不放这里。

export { createWebApi } from "./api";
export { errorMessage } from "./errors";
export type { I18nResources } from "./i18n";
export { default as i18n, en, zhCN } from "./i18n";
export { lazyPage } from "./lazy-page";
export {
  aiMetaQuery,
  createQueryClient,
  klineQuery,
  queryKeys,
  rulesQuery,
  shouldRetry,
  useInvalidatingMutation,
} from "./query";
export type { AlertItem, Realtime, RealtimeOptions, RealtimeState, RealtimeStore } from "./realtime";
export {
  createRealtime,
  useQuote,
  useQuoteSubscription,
  useQuotes,
  useRealtimeConnection,
  useUnreadAlertCount,
} from "./realtime";
export type { RumAppName, RumEvent, RumEventType, RumOptions } from "./rum";
export { initRum } from "./rum";
export type { SessionState, SessionStore } from "./session";
export { createSessionStore } from "./session";
export type { WatchlistGroup, WatchlistState, WatchlistStore } from "./watchlist";
export {
  createWatchlistStore,
  DEFAULT_WATCHLIST_GROUP_ID,
  DEFAULT_WATCHLIST_GROUP_NAME,
  useWatchlistStore,
  WATCHLIST_STORAGE_KEY,
  watchlistStore,
} from "./watchlist";

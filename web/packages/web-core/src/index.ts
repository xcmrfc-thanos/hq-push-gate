// @hq/web-core：pc / h5 共用的 React 侧基础设施（会话、API、查询、实时数据层、通用基础原语）。

export { createWebApi } from "./api";
export { downloadTextFile } from "./download";
export { errorMessage } from "./errors";
export { useDebounce } from "./hooks/use-debounce";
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
export { initRum, reportRumApiFailure } from "./rum";
export type { AppRuntime, AppRuntimeOptions } from "./runtime";
export { createAppRuntime } from "./runtime";
export type { SessionState, SessionStore } from "./session";
export { createSessionStore } from "./session";
export type { TurnstileWidgetProps } from "./turnstile";
export { getTurnstileSiteKey, loadTurnstileScript, TurnstileWidget } from "./turnstile";
export type { ErrorBoundaryFallbackProps, ErrorBoundaryProps } from "./ui/error-boundary";
export { ErrorBoundary } from "./ui/error-boundary";
export type { PctTextProps } from "./ui/pct-text";
export { PctText } from "./ui/pct-text";
export type { RequireAuthProps } from "./ui/require-auth";
export { RequireAuth } from "./ui/require-auth";
export type { WatchlistGroup, WatchlistState, WatchlistStore } from "./watchlist";
export {
  createWatchlistStore,
  DEFAULT_WATCHLIST_GROUP_ID,
  DEFAULT_WATCHLIST_GROUP_NAME,
  useWatchlistStore,
  WATCHLIST_STORAGE_KEY,
  watchlistStore,
} from "./watchlist";

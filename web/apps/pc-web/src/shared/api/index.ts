// 应用级运行时单例（委托 @hq/web-core createAppRuntime）：features 只经此处取实例。
import { createAppRuntime } from "@hq/web-core";

const runtime = createAppRuntime({ storageKey: "hq-auth" });

export const {
  session,
  api,
  queryClient,
  realtime,
  useQuoteSubscription,
  useQuotes,
  useQuote,
  useUnreadAlertCount,
  useConnectionState,
} = runtime;

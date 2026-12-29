// 应用级单例运行时：通过 @hq/web-core createAppRuntime 统一组装会话、API、查询缓存与懒初始化实时层。
import { createAppRuntime } from "@hq/web-core";

export const { session, api, queryClient, realtime, useQuoteSubscription, useQuotes, useQuote, useUnreadAlertCount } =
  createAppRuntime({
    storageKey: "hq-auth-h5",
    alertCap: 200,
  });

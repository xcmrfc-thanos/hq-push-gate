import { ApiClient } from "@hq/api-client";
import { reportRumApiFailure } from "./rum";
import type { SessionStore } from "./session";

/** 会话驱动的 ApiClient：Bearer 取自会话、换发写回会话、换发失败清空会话并补报 RUM 失败。 */
export function createWebApi(session: SessionStore, baseUrl = ""): ApiClient {
  return new ApiClient({
    baseUrl,
    auth: {
      getAccessToken: () => session.getState().accessToken,
      getRefreshToken: () => session.getState().refreshToken,
      onTokensRefreshed: (t) => session.getState().setTokens(t),
      onUnauthorized: () => session.getState().clear(),
    },
    onUnrecovered401: ({ method, path, status }) => reportRumApiFailure(method, baseUrl + path, status),
  });
}

import { ApiClient } from "@hq/api-client";
import type { SessionStore } from "./session";

/** 会话驱动的 ApiClient：Bearer 取自会话、换发写回会话、换发失败清空会话（路由守卫随之跳登录）。 */
export function createWebApi(session: SessionStore, baseUrl = ""): ApiClient {
  return new ApiClient({
    baseUrl,
    auth: {
      getAccessToken: () => session.getState().accessToken,
      getRefreshToken: () => session.getState().refreshToken,
      onTokensRefreshed: (t) => session.getState().setTokens(t),
      onUnauthorized: () => session.getState().clear(),
    },
  });
}

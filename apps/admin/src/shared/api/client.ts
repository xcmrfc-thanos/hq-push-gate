// 内部管理台 API：X-Internal-Token 头 + {code,msg,data} 信封（docs/11 §2）。
// /notify /ai /biz 前缀经 vite proxy 直连内网服务，不经 APISIX。
import { unwrapEnvelope } from "@hq/api-client";
import { createQueryClient } from "@hq/web-core";
import ky, { type Options } from "ky";
import { useInternalToken } from "./token";

export type Upstream = "/notify" | "/ai" | "/biz";

const http = ky.create({
  timeout: 10_000,
  retry: 0,
  throwHttpErrors: false,
  hooks: {
    beforeRequest: [
      (request) => {
        request.headers.set("X-Internal-Token", useInternalToken.getState().token);
      },
    ],
  },
});

/** 统一调用：非信封/非 JSON 响应归一为 ApiError（不再出现「api error code=undefined」）。 */
export async function call<T>(upstream: Upstream, path: string, options: Options = {}): Promise<T> {
  const resp = await http(upstream + path, options);
  return unwrapEnvelope<T>(resp);
}

export const queryClient = createQueryClient();

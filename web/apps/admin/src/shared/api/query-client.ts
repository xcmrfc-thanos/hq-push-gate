import { createQueryClient } from "@hq/web-core";

/** 管理台全局查询缓存：独立模块避免 token 与 client 相互引用。 */
export const queryClient = createQueryClient();

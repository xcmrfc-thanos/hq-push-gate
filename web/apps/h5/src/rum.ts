/**
 * H5 RUM 入口：复用 @hq/web-core 的共用 RUM 实现，app 标识固定为 h5。
 * VITE_RUM_ENDPOINT 未设置时为空操作（no-op），可安全重复调用。
 */
import { initRum as initCoreRum } from "@hq/web-core";

export function initRum(): void {
  initCoreRum({ appName: "h5" });
}

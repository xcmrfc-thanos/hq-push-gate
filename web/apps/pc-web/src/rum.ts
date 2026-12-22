/**
 * pc-web 的 RUM 入口：复用 `@hq/web-core` 抽取的共用实现，固定 app 标识为 `pc-web`。
 * 端点仍由 VITE_RUM_ENDPOINT 控制（未设置时为空操作）；可安全重复调用。
 */
import { initRum as initSharedRum, type RumOptions } from "@hq/web-core";

export function initRum(options: Omit<RumOptions, "appName"> = {}): void {
  initSharedRum({ ...options, appName: "pc-web" });
}

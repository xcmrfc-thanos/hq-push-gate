import { marketLabel, type WebhookEndpointView } from "@hq/shared";

/** 策略雷达交易时段提示：按当前选中市场动态展示，避免把 A 股时段硬编码到其它市场。 */
export function tradingHoursHint(market: string): string {
  if (market === "CRYPTO") return "加密市场 7×24 小时自动扫描（无交易时段限制）";
  return `仅在${marketLabel(market)}交易时段自动扫描`;
}

/** 过滤已禁用的自定义 Hook 端点（选中禁用端点会导致后端 400）。 */
export function filterEnabledEndpoints(endpoints: readonly WebhookEndpointView[] | undefined): WebhookEndpointView[] {
  return (endpoints ?? []).filter((ep) => ep.enabled !== false);
}

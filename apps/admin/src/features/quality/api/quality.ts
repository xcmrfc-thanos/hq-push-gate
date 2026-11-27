import { useQuery } from "@tanstack/react-query";
import { call } from "@/shared/api/client";

export interface DeliveryRuleStat {
  rule_id: number;
  market: string;
  symbol: string;
  pending: number;
  sent: number;
  acked: number;
  expired: number;
}

export const useDeliveryStats = () =>
  useQuery({
    queryKey: ["admin", "delivery-stats"],
    queryFn: ({ signal }) => call<{ rules: DeliveryRuleStat[] }>("/notify", "/internal/v1/stats/delivery", { signal }),
    select: (d) => d.rules,
  });

/** ACK 率 = 已 ACK / 全部投递（无投递返回 null） */
export function ackRate(r: DeliveryRuleStat): number | null {
  const total = r.pending + r.sent + r.acked + r.expired;
  return total === 0 ? null : (r.acked / total) * 100;
}

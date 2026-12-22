import { useQuery } from "@tanstack/react-query";
import { call } from "@/shared/api/client";

export interface MetricsOverviewData {
  ticks_per_min: number;
  klines_24h: number;
  users: number;
  rules_active: number;
}

const KEY = ["admin", "metrics", "overview"] as const;

export const useMetricsOverview = () =>
  useQuery({
    queryKey: KEY,
    queryFn: ({ signal }) => call<MetricsOverviewData>("/biz", "/api/v1/admin/metrics/overview", { signal }),
  });

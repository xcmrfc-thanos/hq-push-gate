import { type ApiClient, ApiError } from "@hq/api-client";
import {
  type MutationFunction,
  QueryClient,
  type QueryKey,
  queryOptions,
  type UseMutationOptions,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";

/** 失败重试策略（与 openmodel 一致）：仅 5xx / 网络错误重试 1 次；4xx 与业务错误不重试；mutation 不重放。 */
export function shouldRetry(failureCount: number, error: unknown): boolean {
  if (failureCount >= 1) return false;
  if (error instanceof ApiError) return error.status >= 500;
  return true;
}

export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: shouldRetry, refetchOnWindowFocus: false, staleTime: 30_000 },
      mutations: { retry: false },
    },
  });
}

/** 查询键集中定义：失效（invalidate）按前缀匹配，键形状变更只改这里。 */
export const queryKeys = {
  aiMeta: () => ["ai", "meta"] as const,
  rules: () => ["rules"] as const,
  radars: () => ["radars"] as const,
  radarLogs: (id: string) => ["radars", id, "logs"] as const,
  hookEndpoints: () => ["hooks", "endpoints"] as const,
  developerConfig: () => ["developer", "config"] as const,
  mePlan: () => ["me", "plan"] as const,
  kline: (market: string, symbol: string, period: number) => ["quote", "kline", market, symbol, period] as const,
};

export const aiMetaQuery = (api: ApiClient) =>
  queryOptions({
    queryKey: queryKeys.aiMeta(),
    queryFn: ({ signal }) => api.aiMeta({ signal }),
    staleTime: 5 * 60_000, // 白名单元数据变化极少
  });

export const rulesQuery = (api: ApiClient) =>
  queryOptions({
    queryKey: queryKeys.rules(),
    queryFn: ({ signal }) => api.listRules({ signal }),
  });

export const klineQuery = (api: ApiClient, market: string, symbol: string, period: number, limit = 500) =>
  queryOptions({
    queryKey: queryKeys.kline(market, symbol, period),
    queryFn: ({ signal }) => api.kline(market, symbol, period, limit, { signal }),
    staleTime: 0, // 实时侧由 WS 增量聚合；切回标的时重新拉历史
  });

/** 成功后按前缀失效相关查询的 mutation（openmodel useInvalidatingMutation 同款）。 */
export function useInvalidatingMutation<TData, TVars>(
  mutationFn: MutationFunction<TData, TVars>,
  invalidate: QueryKey[],
  options: Omit<UseMutationOptions<TData, Error, TVars>, "mutationFn"> = {},
) {
  const qc = useQueryClient();
  return useMutation<TData, Error, TVars>({
    ...options,
    mutationFn,
    onSuccess: async (...args) => {
      await Promise.all(invalidate.map((queryKey) => qc.invalidateQueries({ queryKey })));
      await options.onSuccess?.(...args);
    },
  });
}

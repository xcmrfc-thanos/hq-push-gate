import type { AIChatPrevSummary, CondNode, ScreenFilters } from "@hq/shared";
import { aiMetaQuery } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { api } from "@/shared/api";
import { FREQUENCY_PREVIEW_DAYS } from "../lib/frequency";

export const RESULT_LIMIT = 50;
export const RESULT_LIMIT_OPTIONS = [20, 50, 100, 200] as const;

export const useAIMeta = () => useQuery(aiMetaQuery(api));

export interface ScreenInput {
  condition: CondNode;
  filters?: ScreenFilters;
  market: string;
  sortBy: string;
  limit?: number;
}

/** 条件直查（无 LLM，含市场、排序、返回条数与静态/基本面过滤器）。 */
export const useScreen = () =>
  useMutation({
    mutationFn: ({ condition, filters, market, sortBy, limit }: ScreenInput) =>
      api.aiScreen(condition, limit ?? RESULT_LIMIT, { market, sortBy, filters }),
  });

export interface ChatTurnInput {
  q: string;
  prevCondition: CondNode | null;
  prevFilters: ScreenFilters;
  prevSortBy: string;
  /** 上一轮 result.summary 结构化白名单摘要（prev_summary） */
  prevSummary?: AIChatPrevSummary | null;
  market: string;
  limit?: number;
}

/** 多轮对话式选股：携带上一轮状态与摘要增量编译条件、过滤、排序并产出客观盘面总结。 */
export const useAIChat = () =>
  useMutation({
    mutationFn: (arg: ChatTurnInput) =>
      api.aiChat({
        q: arg.q,
        prev_condition: arg.prevCondition,
        prev_filters: Object.keys(arg.prevFilters).length > 0 ? arg.prevFilters : undefined,
        prev_sort_by: arg.prevSortBy,
        prev_summary: arg.prevSummary ?? undefined,
        market: arg.market,
        limit: arg.limit ?? RESULT_LIMIT,
      }),
  });

/** 近 30 天命中频次预览（保存为策略雷达弹窗自动调用）。 */
export const useFrequencyPreview = (
  condition: CondNode | null,
  filters: ScreenFilters,
  market: string,
  enabled = true,
  days = FREQUENCY_PREVIEW_DAYS,
) =>
  useQuery({
    queryKey: ["ai", "preview-frequency", condition, filters, market, days],
    queryFn: ({ signal }) =>
      api.aiPreviewFrequency(
        {
          condition: condition ?? {},
          filters: Object.keys(filters).length > 0 ? filters : undefined,
          market,
          days,
        },
        { signal },
      ),
    enabled: enabled && condition !== null,
    retry: false,
    staleTime: 0,
  });

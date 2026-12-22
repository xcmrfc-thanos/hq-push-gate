import type { CondNode, ScreenFilters } from "@hq/shared";
import { aiMetaQuery } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { api } from "@/shared/api";

export const RESULT_LIMIT = 50;

export const useAIMeta = () => useQuery(aiMetaQuery(api));

export interface ScreenInput {
  condition: CondNode;
  filters?: ScreenFilters;
  market: string;
  sortBy: string;
}

/** 条件直查（无 LLM，含市场、排序与静态/基本面过滤器） */
export const useScreen = () =>
  useMutation({
    mutationFn: ({ condition, filters, market, sortBy }: ScreenInput) =>
      api.aiScreen(condition, RESULT_LIMIT, { market, sortBy, filters }),
  });

export interface ChatTurnInput {
  q: string;
  prevCondition: CondNode | null;
  prevFilters: ScreenFilters;
  prevSortBy: string;
  market: string;
}

/** 多轮对话式选股（docs/14 P2-2）：携带上一轮状态增量编译条件/过滤/排序并产出客观盘面总结 */
export const useAIChat = () =>
  useMutation({
    mutationFn: (arg: ChatTurnInput) =>
      api.aiChat({
        q: arg.q,
        prev_condition: arg.prevCondition,
        prev_filters: Object.keys(arg.prevFilters).length > 0 ? arg.prevFilters : undefined,
        prev_sort_by: arg.prevSortBy,
        market: arg.market,
        limit: RESULT_LIMIT,
      }),
  });

import type { CondNode } from "@hq/shared";
import { aiMetaQuery } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { api } from "@/shared/api";

export const RESULT_LIMIT = 50;

export const useAIMeta = () => useQuery(aiMetaQuery(api));

/** 条件直查（无 LLM） */
export const useScreen = () =>
  useMutation({ mutationFn: (condition: CondNode) => api.aiScreen(condition, RESULT_LIMIT) });

/** 一句话 → 条件（LLM，仅取条件；结果统一由直查口产出，保证「所见条件 = 所得结果」） */
export const useNl2Condition = () => useMutation({ mutationFn: (q: string) => api.aiQuery(q, 10) });

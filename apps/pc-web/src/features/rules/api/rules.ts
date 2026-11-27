import type { AlertRule } from "@hq/shared";
import { queryKeys, rulesQuery, useInvalidatingMutation } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/shared/api";

export const useRules = () => useQuery(rulesQuery(api));

export const useCreateRule = () =>
  useInvalidatingMutation((rule: AlertRule) => api.createRule(rule), [queryKeys.rules()]);

export const useUpdateRuleStatus = () =>
  useInvalidatingMutation(
    ({ id, enabled }: { id: number; enabled: boolean }) => api.updateRuleStatus(id, enabled ? 1 : 0),
    [queryKeys.rules()],
  );

export const useDeleteRule = () => useInvalidatingMutation((id: number) => api.deleteRule(id), [queryKeys.rules()]);

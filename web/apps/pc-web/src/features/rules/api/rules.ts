import type { AlertRule, DryRunRuleInput } from "@hq/shared";
import { queryKeys, rulesQuery, useInvalidatingMutation } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { api } from "@/shared/api";

export const useRules = () => useQuery(rulesQuery(api));

export const useCreateRule = () =>
  useInvalidatingMutation((rule: AlertRule) => api.createRule(rule), [queryKeys.rules()]);

export const useUpdateRule = () =>
  useInvalidatingMutation(
    ({ id, rule }: { id: string; rule: AlertRule }) => api.updateRule(id, rule),
    [queryKeys.rules()],
  );

export const useUpdateRuleStatus = () =>
  useInvalidatingMutation(
    ({ id, enabled }: { id: string; enabled: boolean }) => api.updateRuleStatus(id, enabled ? 1 : 0),
    [queryKeys.rules()],
  );

export const useDeleteRule = () => useInvalidatingMutation((id: string) => api.deleteRule(id), [queryKeys.rules()]);

export const useDryRunRule = () => useMutation({ mutationFn: (input: DryRunRuleInput) => api.dryRunRule(input) });

export const useBatchToggleRules = () =>
  useInvalidatingMutation(
    ({ ids, status }: { ids: string[]; status: number }) => api.batchToggleRules(ids, status),
    [queryKeys.rules()],
  );

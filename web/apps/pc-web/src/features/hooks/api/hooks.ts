import type { CreateRadarInput, WebhookEndpointInput } from "@hq/shared";
import { queryKeys, useInvalidatingMutation } from "@hq/web-core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/shared/api";

export const useRadars = () =>
  useQuery({
    queryKey: queryKeys.radars(),
    queryFn: ({ signal }) => api.listRadars({ signal }),
  });

export const useCreateRadar = () =>
  useInvalidatingMutation((input: CreateRadarInput) => api.createRadar(input), [queryKeys.radars()]);

export const useUpdateRadar = () =>
  useInvalidatingMutation(
    ({ id, input }: { id: string; input: CreateRadarInput }) => api.updateRadar(id, input),
    [queryKeys.radars()],
  );

export const useToggleRadar = () =>
  useInvalidatingMutation(
    ({ id, status }: { id: string; status: number }) => api.updateRadarStatus(id, status),
    [queryKeys.radars()],
  );

export const useDeleteRadar = () => useInvalidatingMutation((id: string) => api.deleteRadar(id), [queryKeys.radars()]);

export const useRunRadar = () => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.runRadar(id),
    onSuccess: async (_data, id) => {
      await Promise.all([
        qc.invalidateQueries({ queryKey: queryKeys.radars() }),
        qc.invalidateQueries({ queryKey: queryKeys.radarLogs(id) }),
      ]);
    },
  });
};

export const useRadarLogs = (radarId: string | null) =>
  useQuery({
    queryKey: queryKeys.radarLogs(radarId ?? ""),
    queryFn: ({ signal }) => api.listRadarLogs(radarId as string, { signal }),
    enabled: radarId !== null,
  });

export const useReplayRadarLog = (radarId: string) =>
  useInvalidatingMutation((logId: string) => api.replayRadarLog(radarId, logId), [queryKeys.radarLogs(radarId)]);

export const useHookEndpoints = () =>
  useQuery({
    queryKey: queryKeys.hookEndpoints(),
    queryFn: ({ signal }) => api.listHookEndpoints({ signal }),
  });

export const useCreateHookEndpoint = () =>
  useInvalidatingMutation((input: WebhookEndpointInput) => api.createHookEndpoint(input), [queryKeys.hookEndpoints()]);

export const useUpdateHookEndpoint = () =>
  useInvalidatingMutation(
    ({ id, input }: { id: string; input: WebhookEndpointInput }) => api.updateHookEndpoint(id, input),
    [queryKeys.hookEndpoints()],
  );

export const useDeleteHookEndpoint = () =>
  useInvalidatingMutation((id: string) => api.deleteHookEndpoint(id), [queryKeys.hookEndpoints()]);

export const useTestHookEndpoint = () => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.testHookEndpoint(id),
    onSettled: async () => {
      await qc.invalidateQueries({ queryKey: queryKeys.hookEndpoints() });
    },
  });
};

export const useDeveloperConfig = () =>
  useQuery({
    queryKey: queryKeys.developerConfig(),
    queryFn: ({ signal }) => api.getDeveloperConfig({ signal }),
    retry: false,
  });

export const useMyPlan = () =>
  useQuery({
    queryKey: queryKeys.mePlan(),
    queryFn: ({ signal }) => api.getPlan({ signal }),
    retry: false,
  });

export const useCreateDeveloperConfig = () =>
  useInvalidatingMutation(
    ({ pushMode, hookUrl }: { pushMode: "ws" | "webhook"; hookUrl: string }) =>
      api.createDeveloperConfig(pushMode, hookUrl),
    [queryKeys.developerConfig()],
  );

export const useRotateDeveloperConfig = () =>
  useInvalidatingMutation(() => api.rotateDeveloperConfig(), [queryKeys.developerConfig()]);

export const useUpdateDeveloperPush = () =>
  useInvalidatingMutation(
    ({ pushMode, hookUrl }: { pushMode: "ws" | "webhook"; hookUrl: string }) =>
      api.updateDeveloperPush(pushMode, hookUrl),
    [queryKeys.developerConfig()],
  );

export const useTestDeveloperHook = () => useMutation({ mutationFn: () => api.testDeveloperHook() });

export const useUpdateWebhookBindings = () =>
  useInvalidatingMutation(
    (body: { dingtalk?: string; feishu?: string; channelDefault?: string }) => api.updateWebhookBindings(body),
    [queryKeys.mePlan()],
  );

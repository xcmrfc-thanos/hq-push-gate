import type { CreateRadarInput, WebhookEndpointInput } from "@hq/shared";
import { queryKeys, useInvalidatingMutation } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { api } from "@/shared/api";

export const useRadars = () =>
  useQuery({
    queryKey: queryKeys.radars(),
    queryFn: ({ signal }) => api.listRadars({ signal }),
  });

export const useCreateRadar = () =>
  useInvalidatingMutation((input: CreateRadarInput) => api.createRadar(input), [queryKeys.radars()]);

export const useToggleRadar = () =>
  useInvalidatingMutation(
    ({ id, status }: { id: number; status: number }) => api.updateRadarStatus(id, status),
    [queryKeys.radars()],
  );

export const useDeleteRadar = () => useInvalidatingMutation((id: number) => api.deleteRadar(id), [queryKeys.radars()]);

export const useRunRadar = () => useInvalidatingMutation((id: number) => api.runRadar(id), [queryKeys.radars()]);

export const useRadarLogs = (radarId: number | null) =>
  useQuery({
    queryKey: queryKeys.radarLogs(radarId ?? 0),
    queryFn: ({ signal }) => api.listRadarLogs(radarId as number, { signal }),
    enabled: radarId !== null,
  });

export const useReplayRadarLog = (radarId: number) =>
  useInvalidatingMutation((logId: number) => api.replayRadarLog(radarId, logId), [queryKeys.radarLogs(radarId)]);

export const useHookEndpoints = () =>
  useQuery({
    queryKey: queryKeys.hookEndpoints(),
    queryFn: ({ signal }) => api.listHookEndpoints({ signal }),
  });

export const useCreateHookEndpoint = () =>
  useInvalidatingMutation((input: WebhookEndpointInput) => api.createHookEndpoint(input), [queryKeys.hookEndpoints()]);

export const useUpdateHookEndpoint = () =>
  useInvalidatingMutation(
    ({ id, input }: { id: number; input: WebhookEndpointInput }) => api.updateHookEndpoint(id, input),
    [queryKeys.hookEndpoints()],
  );

export const useDeleteHookEndpoint = () =>
  useInvalidatingMutation((id: number) => api.deleteHookEndpoint(id), [queryKeys.hookEndpoints()]);

export const useTestHookEndpoint = () => useMutation({ mutationFn: (id: number) => api.testHookEndpoint(id) });

export const useDeveloperConfig = () =>
  useQuery({
    queryKey: queryKeys.developerConfig(),
    queryFn: ({ signal }) => api.getDeveloperConfig({ signal }),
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
  useMutation({
    mutationFn: (body: { dingtalk?: string; feishu?: string; channelDefault?: string }) =>
      api.updateWebhookBindings(body),
  });

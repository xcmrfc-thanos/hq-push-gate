import { useInvalidatingMutation } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { call } from "@/shared/api/client";

export interface LlmProvider {
  id: number;
  name: string;
  base_url: string;
  /** 服务端已脱敏（mask_secret） */
  api_key: string;
  extra: string | null;
  enabled: boolean;
}

export interface LlmModel {
  id: number;
  provider_id: number;
  model_id: string;
  model_name: string;
  model_type: string;
  weight: number;
  max_tokens: number;
  enabled: boolean;
}

export interface NewProvider {
  name: string;
  base_url: string;
  api_key: string;
}

export interface NewModel {
  provider_id: number;
  model_id: string;
  model_name: string;
  model_type?: string;
  weight?: number;
}

const KEY = ["admin", "llm"] as const;

export const useLlmCatalog = () =>
  useQuery({
    queryKey: KEY,
    queryFn: ({ signal }) =>
      call<{ providers: LlmProvider[]; models: LlmModel[] }>("/ai", "/internal/v1/llm/providers", { signal }),
  });

export const useCreateProvider = () =>
  useInvalidatingMutation(
    (p: NewProvider) => call<{ id: number }>("/ai", "/internal/v1/llm/providers", { method: "POST", json: p }),
    [KEY],
  );

export const useCreateModel = () =>
  useInvalidatingMutation(
    (m: NewModel) => call<{ id: number }>("/ai", "/internal/v1/llm/models", { method: "POST", json: m }),
    [KEY],
  );

export const useToggleProvider = () =>
  useInvalidatingMutation(
    (p: Pick<LlmProvider, "id" | "enabled">) =>
      call<null>("/ai", `/internal/v1/llm/providers/${p.id}`, { method: "PUT", json: { enabled: !p.enabled } }),
    [KEY],
  );

export const useToggleModel = () =>
  useInvalidatingMutation(
    (m: Pick<LlmModel, "id" | "enabled">) =>
      call<null>("/ai", `/internal/v1/llm/models/${m.id}`, { method: "PUT", json: { enabled: !m.enabled } }),
    [KEY],
  );

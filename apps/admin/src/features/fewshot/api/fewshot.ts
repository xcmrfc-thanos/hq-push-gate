import { useInvalidatingMutation } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { call } from "@/shared/api/client";

export interface FewshotSample {
  id: number;
  question: string;
  condition_json: string | null;
  source: string;
  status: string;
  hit_count: number;
  created_at: string;
}

export type FewshotStatus = "ACTIVE" | "PENDING" | "REJECTED";

const KEY = ["admin", "fewshot"] as const;

export const useFewshotSamples = (status?: string) =>
  useQuery({
    queryKey: [...KEY, "list", status ?? "all"],
    queryFn: ({ signal }) => {
      const q = status ? `?status=${encodeURIComponent(status)}` : "";
      return call<{ samples: FewshotSample[] }>("/ai", `/internal/v1/fewshot${q}`, { signal });
    },
    select: (d) => d.samples,
  });

export const useFewshotStats = () =>
  useQuery({
    queryKey: [...KEY, "stats"],
    queryFn: ({ signal }) => call<{ counts: Record<string, number> }>("/ai", "/internal/v1/fewshot/stats", { signal }),
    select: (d) => d.counts,
  });

export const usePatchFewshot = () =>
  useInvalidatingMutation(
    ({ id, ...patch }: { id: number; status?: FewshotStatus; condition_json?: string }) =>
      call<null>("/ai", `/internal/v1/fewshot/${id}`, { method: "PATCH", json: patch }),
    [KEY],
  );

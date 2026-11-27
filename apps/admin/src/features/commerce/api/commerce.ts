import { useMutation } from "@tanstack/react-query";
import { call } from "@/shared/api/client";

export interface GrantPlanReq {
  userId: number;
  planType: string;
  expireTime?: number;
  operator: string;
}

export const useGrantPlan = () =>
  useMutation({
    mutationFn: (p: GrantPlanReq) => call<unknown>("/biz", "/api/v1/admin/commerce/grant", { method: "POST", json: p }),
  });

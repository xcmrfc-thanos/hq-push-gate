import type { StrategyRadar } from "@hq/shared";
import { Form } from "antd";
import { useMemo, useState } from "react";
import { useNotify } from "@/shared/ui/notify";
import { useDeleteRadar, useHookEndpoints, useRadars, useRunRadar, useToggleRadar, useUpdateRadar } from "../api/hooks";
import { buildRadarUpdateInput, parseEndpointIdsJson, type RadarEditFormValues } from "../lib/forms";

/** 策略雷达标签页 Headless 控制器。 */
export function useRadarsTab() {
  const notify = useNotify();
  const radars = useRadars();
  const endpoints = useHookEndpoints();
  const toggle = useToggleRadar();
  const updateRadar = useUpdateRadar();
  const remove = useDeleteRadar();
  const run = useRunRadar();

  const [logRadar, setLogRadar] = useState<StrategyRadar | null>(null);
  const [editRadar, setEditRadar] = useState<StrategyRadar | null>(null);
  const [editForm] = Form.useForm<RadarEditFormValues>();

  const endpointNames = useMemo(() => new Map((endpoints.data ?? []).map((ep) => [ep.id, ep.name])), [endpoints.data]);
  const endpointOptions = useMemo(
    () =>
      (endpoints.data ?? [])
        .filter((ep) => ep.enabled !== false)
        .map((ep) => ({ value: ep.id, label: `${ep.name}（${ep.endpointType}）` })),
    [endpoints.data],
  );

  const openEdit = (r: StrategyRadar) => {
    setEditRadar(r);
    editForm.setFieldsValue({
      name: r.name,
      market: r.market,
      intervalSec: r.intervalSec,
      channelPrefer: r.channelPrefer,
      endpointIds: parseEndpointIdsJson(r.endpointIdsJson),
      tradingHoursOnly: r.tradingHoursOnly === 1,
      cooldownSec: r.cooldownSec,
    });
  };

  const onEditSubmit = (v: RadarEditFormValues) => {
    if (!editRadar) return;
    updateRadar.mutate(
      { id: editRadar.id, input: buildRadarUpdateInput(editRadar, v) },
      {
        onSuccess: () => {
          setEditRadar(null);
          notify.success("雷达已更新");
        },
        onError: (e) => notify.error(e),
      },
    );
  };

  const onRunNow = (r: StrategyRadar) => {
    run.mutate(r.id, {
      onSuccess: (out) => {
        if (!out.pushed) {
          notify.success(`扫描完成：当前命中 ${out.hitCount} 只标的，无新入池变动`);
          return;
        }
        if (out.delivered) {
          notify.success(
            `扫描命中 ${out.hitCount} 只（新入池 ${out.enteredCount}），Hook 推送成功（HTTP ${out.statusCode ?? 200}，${out.latencyMs ?? 0}ms）`,
          );
        } else {
          notify.warning(
            `扫描命中 ${out.hitCount} 只，Hook 推送失败（HTTP ${out.statusCode ?? "—"}）：${out.errorMsg ?? "请检查渠道配置"}`,
          );
        }
      },
      onError: (e) => notify.error(e),
    });
  };

  const onToggle = (id: string, enabled: boolean) => {
    toggle.mutate(
      { id, status: enabled ? 1 : 0 },
      {
        onSuccess: () => notify.success(enabled ? "雷达已启用" : "雷达已暂停"),
        onError: (e) => notify.error(e),
      },
    );
  };

  const onDelete = (id: string) => {
    remove.mutate(id, {
      onSuccess: () => notify.success("已删除"),
      onError: (e) => notify.error(e),
    });
  };

  return {
    radars,
    endpoints,
    endpointNames,
    endpointOptions,
    logRadar,
    setLogRadar,
    editRadar,
    setEditRadar,
    editForm,
    updating: updateRadar.isPending,
    runningRadarId: run.isPending ? run.variables : undefined,
    openEdit,
    onEditSubmit,
    onRunNow,
    onToggle,
    onDelete,
  };
}

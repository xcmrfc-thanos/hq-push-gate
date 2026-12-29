import type { AlertRule, DryRunRuleResp } from "@hq/shared";
import { useDebounce } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Form } from "antd";
import { useMemo, useState } from "react";
import { useHookEndpoints } from "@/features/hooks";
import { api } from "@/shared/api";
import { useNotify } from "@/shared/ui/notify";
import {
  useBatchToggleRules,
  useCreateRule,
  useDeleteRule,
  useDryRunRule,
  useRules,
  useUpdateRule,
  useUpdateRuleStatus,
} from "../api/rules";
import {
  buildDryRunInput,
  buildRulePayload,
  parseRuleToForm,
  type RuleFormValues,
  toSymbolOptions,
} from "../lib/rule-condition";

/** 预警规则页 Headless 控制器：聚合表单、批量启停、防抖标的检索与即时试跑状态。 */
export function useRulesController() {
  const [form] = Form.useForm<RuleFormValues>();
  const notify = useNotify();
  const rules = useRules();
  const endpoints = useHookEndpoints();
  const create = useCreateRule();
  const update = useUpdateRule();
  const updateStatus = useUpdateRuleStatus();
  const remove = useDeleteRule();
  const batchToggle = useBatchToggleRules();
  const dryRun = useDryRunRule();

  const [editing, setEditing] = useState<AlertRule | null>(null);
  const [selectedRowKeys, setSelectedRowKeys] = useState<string[]>([]);
  const [dryRunTarget, setDryRunTarget] = useState<AlertRule | null>(null);
  const [dryRunResult, setDryRunResult] = useState<DryRunRuleResp | null>(null);
  const [symbolKeyword, setSymbolKeyword] = useState("");
  const debouncedKeyword = useDebounce(symbolKeyword.trim(), 250);
  const kind = Form.useWatch("kind", form);
  const market = Form.useWatch("market", form) ?? "A_SHARE";

  const symbolSearch = useQuery({
    queryKey: ["quote", "search", market, debouncedKeyword] as const,
    queryFn: ({ signal }) => api.searchQuotes(debouncedKeyword, market, { signal }),
    enabled: debouncedKeyword.length > 0,
    staleTime: 60_000,
  });

  const symbolOptions = useMemo(() => toSymbolOptions(symbolSearch.data ?? []), [symbolSearch.data]);
  const endpointOptions = useMemo(
    () =>
      (endpoints.data ?? [])
        .filter((ep) => ep.enabled !== false)
        .map((ep) => ({ value: ep.id, label: `${ep.name}（${ep.endpointType}）` })),
    [endpoints.data],
  );

  const resetForm = () => {
    setEditing(null);
    setSymbolKeyword("");
    form.resetFields();
  };

  const startEdit = (rule: AlertRule) => {
    setEditing(rule);
    setSymbolKeyword("");
    form.setFieldsValue(parseRuleToForm(rule));
  };

  const startClone = (rule: AlertRule) => {
    setEditing(null);
    setSymbolKeyword("");
    form.resetFields();
    form.setFieldsValue(parseRuleToForm(rule));
    notify.success("已克隆规则参数，修改后点击新增保存");
  };

  const startDryRun = (rule: AlertRule) => {
    setDryRunTarget(rule);
    setDryRunResult(null);
    dryRun.mutate(buildDryRunInput(rule), {
      onSuccess: (res) => setDryRunResult(res),
      onError: (e) => {
        setDryRunTarget(null);
        notify.error(e);
      },
    });
  };

  const closeDryRun = () => setDryRunTarget(null);

  const toggleBatch = (status: number) => {
    if (selectedRowKeys.length === 0) return;
    if (selectedRowKeys.length > 50) {
      notify.warning("单次批量操作最多 50 条规则");
      return;
    }
    batchToggle.mutate(
      { ids: selectedRowKeys, status },
      {
        onSuccess: (res) => {
          notify.success(`已${status === 1 ? "启用" : "暂停"} ${res.updated} 条规则`);
          setSelectedRowKeys([]);
        },
        onError: (e) => notify.error(e),
      },
    );
  };

  const onSubmit = (v: RuleFormValues) => {
    const payload = buildRulePayload(v, editing);
    if (editing?.id) {
      update.mutate(
        { id: editing.id, rule: payload },
        {
          onSuccess: () => {
            notify.success("规则已更新");
            resetForm();
          },
          onError: (e) => notify.error(e),
        },
      );
      return;
    }
    create.mutate(payload, {
      onSuccess: () => {
        notify.success("规则已创建");
        resetForm();
      },
      onError: (e) => notify.error(e),
    });
  };

  const onToggleStatus = (id: string, enabled: boolean) => {
    updateStatus.mutate({ id, enabled }, { onError: (e) => notify.error(e) });
  };

  const onDeleteRule = (id: string) =>
    remove.mutateAsync(id).then(
      () => notify.success("规则已删除"),
      (e) => notify.error(e),
    );

  return {
    form,
    rules,
    endpoints,
    editing,
    kind,
    saving: create.isPending || update.isPending,
    selectedRowKeys,
    setSelectedRowKeys,
    dryRunTarget,
    dryRunResult,
    dryRunPending: dryRun.isPending,
    batchPending: batchToggle.isPending,
    statusPendingId: updateStatus.isPending ? updateStatus.variables?.id : undefined,
    symbolOptions,
    symbolSearching: symbolSearch.isFetching,
    setSymbolKeyword,
    endpointOptions,
    resetForm,
    startEdit,
    startClone,
    startDryRun,
    closeDryRun,
    toggleBatch,
    onSubmit,
    onToggleStatus,
    onDeleteRule,
  };
}

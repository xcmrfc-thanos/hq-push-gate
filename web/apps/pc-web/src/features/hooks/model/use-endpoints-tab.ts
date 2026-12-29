import type { WebhookEndpoint } from "@hq/shared";
import { Form } from "antd";
import { useState } from "react";
import { useNotify } from "@/shared/ui/notify";
import {
  useCreateHookEndpoint,
  useDeleteHookEndpoint,
  useHookEndpoints,
  useTestHookEndpoint,
  useUpdateHookEndpoint,
} from "../api/hooks";
import {
  buildEndpointFormValues,
  buildEndpointInputFromForm,
  buildEndpointUpdatePayload,
  type EndpointFormValues,
  QUIET_HOURS_DEFAULT_END,
  QUIET_HOURS_DEFAULT_START,
  QUIET_HOURS_DEFAULT_TZ,
} from "../lib/forms";

/** 多端点 Hook 管理页 Headless 控制器。 */
export function useEndpointsTab() {
  const notify = useNotify();
  const list = useHookEndpoints();
  const create = useCreateHookEndpoint();
  const update = useUpdateHookEndpoint();
  const remove = useDeleteHookEndpoint();
  const test = useTestHookEndpoint();

  const [editing, setEditing] = useState<WebhookEndpoint | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [form] = Form.useForm<EndpointFormValues>();

  const openCreate = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({
      name: "",
      endpointType: "webhook",
      url: "",
      secret: "",
      clearSecret: false,
      templateBody: "",
      tradingHoursOnly: false,
      enabled: true,
      batchWindowSec: 0,
      quietHoursEnabled: false,
      quietHoursStart: QUIET_HOURS_DEFAULT_START,
      quietHoursEnd: QUIET_HOURS_DEFAULT_END,
      quietHoursTz: QUIET_HOURS_DEFAULT_TZ,
    });
    setModalOpen(true);
  };

  const openEdit = (ep: WebhookEndpoint) => {
    setEditing(ep);
    form.resetFields();
    form.setFieldsValue(buildEndpointFormValues(ep));
    setModalOpen(true);
  };

  const onFinish = (v: EndpointFormValues) => {
    const input = buildEndpointInputFromForm(v);
    if (editing) {
      update.mutate(
        { id: editing.id, input: buildEndpointUpdatePayload(input) },
        {
          onSuccess: () => {
            setModalOpen(false);
            notify.success("端点已更新");
          },
          onError: (e) => notify.error(e),
        },
      );
      return;
    }
    create.mutate(
      { ...input, secret: input.secret?.trim() ? input.secret : undefined, clearSecret: undefined },
      {
        onSuccess: () => {
          setModalOpen(false);
          notify.success("Hook 端点已创建");
        },
        onError: (e) => notify.error(e),
      },
    );
  };

  const onTestEndpoint = (ep: WebhookEndpoint) => {
    const degraded = ep.healthStatus === "degraded";
    test.mutate(ep.id, {
      onSuccess: (r) =>
        notify.success(
          degraded
            ? `端点已恢复健康（HTTP ${r.status_code ?? 200}，${r.latency_ms ?? 0}ms）`
            : `端点测试通过（HTTP ${r.status_code ?? 200}，${r.latency_ms ?? 0}ms）`,
        ),
      onError: (e) => notify.error(e),
    });
  };

  const onDeleteEndpoint = (id: string) => {
    remove.mutate(id, {
      onSuccess: () => notify.success("已删除"),
      onError: (e) => notify.error(e),
    });
  };

  return {
    list,
    form,
    editing,
    modalOpen,
    setModalOpen,
    submitting: create.isPending || update.isPending,
    testingId: test.isPending ? test.variables : undefined,
    openCreate,
    openEdit,
    onFinish,
    onTestEndpoint,
    onDeleteEndpoint,
  };
}

import { Form } from "antd";
import { useEffect, useState } from "react";
import { useNotify } from "@/shared/ui/notify";
import {
  useCreateDeveloperConfig,
  useDeveloperConfig,
  useRotateDeveloperConfig,
  useTestDeveloperHook,
  useUpdateDeveloperPush,
} from "../api/hooks";
import { isDeveloperConfigNotActivated } from "../lib/forms";

export interface DeveloperPushFormValues {
  pushMode: "ws" | "webhook";
  hookUrl: string;
}

/** 开放平台 AK/SK 与开发者 Webhook 配置控制器。 */
export function useOpenPlatformTab() {
  const notify = useNotify();
  const devCfg = useDeveloperConfig();
  const createDev = useCreateDeveloperConfig();
  const rotateDev = useRotateDeveloperConfig();
  const updatePush = useUpdateDeveloperPush();
  const testHook = useTestDeveloperHook();
  const [issuedSecret, setIssuedSecret] = useState<{ ak: string; sk: string } | null>(null);
  const [pushForm] = Form.useForm<DeveloperPushFormValues>();

  const cfg = devCfg.data;
  const notActivated = devCfg.isError && isDeveloperConfigNotActivated(devCfg.error);

  useEffect(() => {
    if (!cfg) return;
    pushForm.setFieldsValue({ pushMode: cfg.push_mode, hookUrl: cfg.hook_url });
  }, [cfg, pushForm]);

  const onCreateCredentials = () => {
    createDev.mutate(
      { pushMode: "ws", hookUrl: "" },
      {
        onSuccess: (r) => setIssuedSecret({ ak: r.access_key, sk: r.app_secret }),
        onError: (e) => notify.error(e),
      },
    );
  };

  const onRotateSecret = () => {
    rotateDev.mutate(undefined, {
      onSuccess: (r) => setIssuedSecret({ ak: r.access_key, sk: r.app_secret }),
      onError: (e) => notify.error(e),
    });
  };

  const onTestPing = () => {
    testHook.mutate(undefined, {
      onSuccess: (r) =>
        notify.success(`测试事件 hook_ping 已送达（HTTP ${r.status_code ?? 200}，耗时 ${r.latency_ms ?? 0}ms）`),
      onError: (e) => notify.error(e),
    });
  };

  const onSavePush = (v: DeveloperPushFormValues) => {
    updatePush.mutate(v, {
      onSuccess: () => notify.success("Webhook 配置已更新"),
      onError: (e) => notify.error(e),
    });
  };

  return {
    devCfg,
    cfg,
    notActivated,
    pushForm,
    issuedSecret,
    setIssuedSecret,
    creating: createDev.isPending,
    rotating: rotateDev.isPending,
    testing: testHook.isPending,
    savingPush: updatePush.isPending,
    onCreateCredentials,
    onRotateSecret,
    onTestPing,
    onSavePush,
  };
}

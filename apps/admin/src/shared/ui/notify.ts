import { errorMessage } from "@hq/web-core";
import { App } from "antd";
import { useMemo } from "react";

/** 内部口令错误对管理台的含义 */
const ADMIN_ERRORS = { 40101: "X-Internal-Token 无效或缺失" };

export function useNotify() {
  const { message } = App.useApp();
  return useMemo(
    () => ({
      success: (text: string) => void message.success(text),
      warning: (text: string) => void message.warning(text),
      error: (e: unknown) => void message.error(errorMessage(e, ADMIN_ERRORS)),
    }),
    [message],
  );
}

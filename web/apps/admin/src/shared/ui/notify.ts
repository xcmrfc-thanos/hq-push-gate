import { errorMessage } from "@hq/web-core";
import { App } from "antd";
import { useMemo } from "react";

/** 内部管理口令鉴权错误码映射（后端统一返回 40103） */
const ADMIN_ERRORS = { 40103: "X-Internal-Token 无效或缺失" };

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

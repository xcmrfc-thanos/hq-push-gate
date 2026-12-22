import { errorMessage } from "@hq/web-core";
import { App } from "antd";
import { useMemo } from "react";

/** 统一提示：经 AntD App 上下文（随主题），错误一律转本地化文案（不直接展示 error.message）。 */
export function useNotify() {
  const { message } = App.useApp();
  return useMemo(
    () => ({
      success: (text: string) => void message.success(text),
      warning: (text: string) => void message.warning(text),
      error: (e: unknown, overrides?: Record<number, string>) => void message.error(errorMessage(e, overrides)),
    }),
    [message],
  );
}

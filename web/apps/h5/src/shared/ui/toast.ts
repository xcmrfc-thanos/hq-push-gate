import { errorMessage } from "@hq/web-core";
import { Toast } from "antd-mobile";

/** 统一提示：错误一律转本地化文案（不直接展示 error.message）。 */
export const toast = {
  info: (content: string): void => {
    Toast.show({ content });
  },
  success: (content: string): void => {
    Toast.show({ icon: "success", content });
  },
  error: (e: unknown, overrides?: Record<number, string>): void => {
    Toast.show({ icon: "fail", content: errorMessage(e, overrides) });
  },
};

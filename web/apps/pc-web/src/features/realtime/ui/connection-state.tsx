import { Badge } from "antd";
import { useConnectionState } from "@/shared/api";

const LABELS = {
  open: "已连接",
  connecting: "连接中",
  closed: "已断开",
  auth_expired: "登录已过期，请重新登录",
} as const;
const STATUS = { open: "success", connecting: "warning", closed: "error", auth_expired: "error" } as const;

/** WS 连接状态（文字 + 色点，不单靠颜色表达状态）。 */
export function ConnectionState() {
  const state = useConnectionState();
  return (
    <span data-ws-state={state}>
      <Badge status={STATUS[state]} text={LABELS[state]} className={state === "open" ? "ws-live" : undefined} />
    </span>
  );
}

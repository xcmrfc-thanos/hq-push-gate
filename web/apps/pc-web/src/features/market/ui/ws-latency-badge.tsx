import type { SocketState } from "@hq/api-client";
import { Badge, Tag, Tooltip } from "antd";
import { realtime } from "@/shared/api";

const STATE_LABEL: Record<SocketState, string> = {
  open: "已连接",
  connecting: "连接中",
  closed: "已断开",
  auth_expired: "登录已过期",
};

const STATE_STATUS = {
  open: "success",
  connecting: "warning",
  closed: "error",
  auth_expired: "error",
} as const;

/** RTT 徽章文案：未收到 pong 时展示占位，避免误报 0ms。 */
export function formatRtt(lastRttMs: number | null | undefined): string {
  if (lastRttMs === null || lastRttMs === undefined || !Number.isFinite(lastRttMs)) return "RTT —";
  return `RTT ${Math.max(0, Math.round(lastRttMs))}ms`;
}

export function rttTagColor(lastRttMs: number | null | undefined): string {
  if (lastRttMs === null || lastRttMs === undefined || !Number.isFinite(lastRttMs)) return "default";
  if (lastRttMs <= 100) return "green";
  if (lastRttMs <= 300) return "gold";
  return "red";
}

/** 纯展示组件：WS 连接状态 + RTT 延迟徽章（便于单测无副作用）。 */
export function WsLatencyBadge({ state, lastRttMs }: { state: SocketState; lastRttMs: number | null }) {
  return (
    <span
      data-ws-state={state}
      data-rtt-ms={lastRttMs ?? ""}
      style={{ display: "inline-flex", alignItems: "center", gap: 8 }}
    >
      <Badge
        status={STATE_STATUS[state]}
        text={STATE_LABEL[state]}
        className={state === "open" ? "ws-live" : undefined}
      />
      <Tooltip title="WebSocket ping/pong 往返延迟">
        <Tag color={rttTagColor(lastRttMs)} style={{ marginInlineEnd: 0 }}>
          {formatRtt(lastRttMs)}
        </Tag>
      </Tooltip>
    </span>
  );
}

/** 从实时层订阅连接状态与 lastRttMs（wsClient pong 回写）。 */
export function MarketWsBadge() {
  const state = realtime.store((s) => s.connection);
  const lastRttMs = realtime.store((s) => s.lastRttMs);
  return <WsLatencyBadge state={state} lastRttMs={lastRttMs} />;
}

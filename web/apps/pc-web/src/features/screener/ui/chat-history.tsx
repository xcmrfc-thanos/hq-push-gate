import { Typography, theme } from "antd";
import type { ChatBubble } from "../lib/chat";

/** 多轮对话气泡历史（基于 AntD 主题令牌着色，适配暗色模式对比度）。 */
export function ChatHistory({ bubbles }: { bubbles: readonly ChatBubble[] }) {
  const { token } = theme.useToken();
  if (bubbles.length === 0) return null;

  return (
    <div data-testid="chat-history" style={{ marginBottom: 10, maxHeight: 240, overflowY: "auto" }}>
      {bubbles.map((b) => (
        <div
          key={b.id}
          className={`chat-bubble chat-bubble-${b.role}`}
          data-role={b.role}
          style={{
            display: "flex",
            justifyContent: b.role === "user" ? "flex-end" : "flex-start",
            marginBottom: 6,
          }}
        >
          <div
            style={{
              maxWidth: "82%",
              padding: "6px 10px",
              borderRadius: 8,
              whiteSpace: "pre-wrap",
              fontSize: 13,
              color: token.colorText,
              background: b.role === "user" ? token.colorPrimaryBg : token.colorSuccessBg,
              border: `1px solid ${b.role === "user" ? token.colorPrimaryBorder : token.colorSuccessBorder}`,
            }}
          >
            <Typography.Text strong style={{ fontSize: 11, display: "block" }}>
              {b.role === "user" ? "你" : "AI"}
            </Typography.Text>
            <div>{b.text}</div>
          </div>
        </div>
      ))}
    </div>
  );
}

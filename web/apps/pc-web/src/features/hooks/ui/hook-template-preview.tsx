import type { WebhookEndpointType } from "@hq/shared";
import { Alert, Space, Tag, Typography, theme } from "antd";
import { useMemo } from "react";
import { buildHookTemplatePreview } from "../lib/template-preview";

/** Hook 模板实时预览面板（基于 AntD 主题令牌，适配明暗双主题对比度）。 */
export function HookTemplatePreviewPanel({
  endpointType,
  templateBody,
}: {
  endpointType: WebhookEndpointType;
  templateBody?: string;
}) {
  const { token } = theme.useToken();
  const preview = useMemo(() => buildHookTemplatePreview(endpointType, templateBody), [endpointType, templateBody]);
  const pct = Number(preview.sample.pct);
  const kindLabel =
    preview.kind === "json"
      ? preview.jsonValid
        ? "最终 JSON"
        : "非 JSON 文本"
      : preview.kind === "feishu-card"
        ? "飞书卡片"
        : "Markdown";

  return (
    <div
      data-testid="hook-template-preview"
      style={{
        border: `1px dashed ${token.colorBorder}`,
        borderRadius: 8,
        padding: 12,
        background: token.colorFillAlter,
      }}
    >
      <Space size={6} wrap style={{ marginBottom: 8 }}>
        <Typography.Text strong>{preview.title}</Typography.Text>
        <Tag
          color={
            preview.kind === "json"
              ? preview.jsonValid
                ? "blue"
                : "orange"
              : preview.kind === "feishu-card"
                ? "cyan"
                : "purple"
          }
        >
          {kindLabel}
        </Tag>
        {preview.isDefault && <Tag>默认模板</Tag>}
      </Space>
      <Space size={4} wrap style={{ marginBottom: 8 }}>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          模拟样本：
        </Typography.Text>
        <Tag color="geekblue">{String(preview.sample.name)}</Tag>
        <Tag>{String(preview.sample.symbol)}</Tag>
        <Tag>现价 {String(preview.sample.price)}</Tag>
        <Tag color={pct >= 0 ? "red" : "green"}>涨幅 {String(preview.sample.pct)}%</Tag>
      </Space>
      {preview.kind === "json" && !preview.jsonValid && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 8 }}
          title="当前模板渲染结果不是合法 JSON，Webhook 将按纯文本发送"
        />
      )}
      <pre
        style={{
          margin: 0,
          padding: 10,
          background: token.colorBgLayout,
          color: token.colorText,
          border: `1px solid ${token.colorBorderSecondary}`,
          borderRadius: 6,
          maxHeight: 220,
          overflow: "auto",
          whiteSpace: "pre-wrap",
          wordBreak: "break-word",
          fontSize: 12,
        }}
      >
        {preview.content || "（空模板无输出）"}
      </pre>
    </div>
  );
}

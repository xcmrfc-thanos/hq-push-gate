import {
  HOOK_TEMPLATE_SAMPLE,
  HOOK_TEMPLATE_VARIABLES,
  renderHookTemplatePreview,
  type WebhookEndpointType,
} from "@hq/shared";

/** 统一 12 个规范变量构建的内置模拟样本（剔除历史遗留非规范字段）。 */
export function buildCanonicalTemplateSample(): Record<string, unknown> {
  const sample: Record<string, unknown> = {};
  for (const key of HOOK_TEMPLATE_VARIABLES) {
    sample[key] = HOOK_TEMPLATE_SAMPLE[key];
  }
  return sample;
}

/** 模板输入框底部变量清单文案（与后端 12 个规范变量一一对齐）。 */
export const HOOK_TEMPLATE_VARS_HELP = `可用变量：${HOOK_TEMPLATE_VARIABLES.map((v) => `{{${v}}}`).join(" ")}`;

export interface HookTemplatePreviewModel {
  kind: "json" | "feishu-card" | "markdown";
  title: string;
  content: string;
  rendered: string;
  jsonValid: boolean;
  isDefault: boolean;
  sample: Record<string, unknown>;
}

function defaultTemplateForType(endpointType: WebhookEndpointType, sample: Record<string, unknown>): string {
  switch (endpointType) {
    case "feishu":
      return "【{{name}}（{{symbol}}）】现价 {{price}}，涨幅 {{pct}}%（{{title}}）";
    case "dd":
      return "### {{name}}（{{symbol}}）\n- 现价：{{price}}\n- 涨幅：{{pct}}%\n- 详情：{{detail}}";
    case "wecom":
      return "**{{name}}（{{symbol}}）** 现价 **{{price}}**，涨幅 **{{pct}}%**（{{title}}）";
    default:
      return JSON.stringify(sample, null, 2);
  }
}

/**
 * 端点模板实时预览（纯内存渲染，统一对齐 12 个规范模板变量）：
 * - webhook：渲染最终 JSON（合法 JSON 自动美化，非法 JSON 保留原文并标记）；
 * - feishu：组装飞书交互卡片 JSON；
 * - dd / wecom：输出钉钉 / 企业微信 Markdown 渲染文本。
 */
export function buildHookTemplatePreview(
  endpointType: WebhookEndpointType,
  templateBody?: string | null,
): HookTemplatePreviewModel {
  const sample = buildCanonicalTemplateSample();
  const rawTemplate = (templateBody ?? "").trim();
  const isDefault = rawTemplate.length === 0;
  const template = isDefault ? defaultTemplateForType(endpointType, sample) : rawTemplate;
  const rendered = renderHookTemplatePreview(template, sample);

  if (endpointType === "webhook") {
    let content = rendered;
    let jsonValid = false;
    try {
      const parsed: unknown = JSON.parse(rendered);
      content = JSON.stringify(parsed, null, 2);
      jsonValid = true;
    } catch {
      content = rendered;
      jsonValid = false;
    }
    return {
      kind: "json",
      title: isDefault ? "最终 Webhook JSON（默认模板）" : "最终 Webhook JSON",
      content,
      rendered,
      jsonValid,
      isDefault,
      sample,
    };
  }

  if (endpointType === "feishu") {
    const card = {
      msg_type: "interactive",
      card: {
        header: {
          title: { tag: "plain_text", content: `${String(sample.name)}（${String(sample.symbol)}）` },
        },
        elements: [{ tag: "markdown", content: rendered }],
      },
    };
    return {
      kind: "feishu-card",
      title: isDefault ? "飞书卡片预览（默认模板）" : "飞书卡片预览",
      content: JSON.stringify(card, null, 2),
      rendered,
      jsonValid: true,
      isDefault,
      sample,
    };
  }

  return {
    kind: "markdown",
    title: `${endpointType === "dd" ? "钉钉" : "企业微信"} Markdown 预览${isDefault ? "（默认模板）" : ""}`,
    content: rendered,
    rendered,
    jsonValid: false,
    isDefault,
    sample,
  };
}

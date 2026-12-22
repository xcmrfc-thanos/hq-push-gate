export interface ImBindingFormValues {
  feishu?: string;
  dingtalk?: string;
  channelDefault?: string;
}

export interface WebhookBindingPayload {
  feishu?: string;
  dingtalk?: string;
  channelDefault?: string;
}

/**
 * 仅提交用户显式改动过的绑定字段：未修改字段为 undefined（JSON 序列化时省略，不覆盖后端）；
 * 改动后为空（含 Select 清空）传空串 ""，表示显式清空绑定。
 */
export function buildWebhookBindingPayload(
  values: ImBindingFormValues,
  dirtyFields: ReadonlySet<string>,
): WebhookBindingPayload {
  return {
    feishu: dirtyFields.has("feishu") ? (values.feishu ?? "") : undefined,
    dingtalk: dirtyFields.has("dingtalk") ? (values.dingtalk ?? "") : undefined,
    channelDefault: dirtyFields.has("channelDefault") ? (values.channelDefault ?? "") : undefined,
  };
}

/** 校验开发者 Webhook 回调地址：非空必须以 https:// 开头；webhook 模式下必填。 */
export function validateHttpsHookUrl(value: string | undefined, pushMode?: string): string | null {
  const v = (value ?? "").trim();
  if (!v) {
    return pushMode === "webhook" ? "Webhook 模式必须填写 https:// 回调地址" : null;
  }
  if (!v.startsWith("https://")) return "回调地址必须以 https:// 开头";
  return null;
}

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

const MASK_MARKER = "***";

/** 服务端回显的脱敏掩码串（URL query 值或 `|secret` 段含 `***`），不得原样回传后端。 */
export function isMaskedWebhookValue(value: string | null | undefined): boolean {
  return typeof value === "string" && value.includes(MASK_MARKER);
}

/**
 * 判断单个绑定字段是否构成“实际改动”：掩码回显（含 `***`）与原始值相同均不算改动。
 * 显式清空（原值非空、当前为空串）与原值不同，算改动。
 */
export function isWebhookBindingFieldDirty(
  field: keyof ImBindingFormValues,
  value: string | null | undefined,
  originalValues?: ImBindingFormValues,
): boolean {
  const current = value ?? "";
  if (isMaskedWebhookValue(current)) return false;
  if (originalValues) return current !== (originalValues[field] ?? "");
  return true;
}

/**
 * 仅提交用户显式改动过、且非服务端掩码回显的绑定字段：
 * - 未修改/掩码回显字段为 undefined（JSON 序列化时省略，不覆盖后端）；
 * - 改动后为空（含 Select 清空）传空串 ""，表示显式清空绑定。
 */
export function buildWebhookBindingPayload(
  values: ImBindingFormValues,
  dirtyFields: ReadonlySet<string>,
  originalValues?: ImBindingFormValues,
): WebhookBindingPayload {
  const pick = (field: keyof ImBindingFormValues): string | undefined => {
    if (!dirtyFields.has(field)) return undefined;
    if (!isWebhookBindingFieldDirty(field, values[field], originalValues)) return undefined;
    return values[field] ?? "";
  };
  return {
    feishu: pick("feishu"),
    dingtalk: pick("dingtalk"),
    channelDefault: pick("channelDefault"),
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

import type { AIFieldMeta } from "@hq/shared";

/** enum 下拉可选项统一用 String(v) 展示；提交时若 schema 选项全为整数字符串则还原为整数。 */
export function coerceEnumSelection(values: readonly string[] | undefined, selected: string): string | number {
  if (values && values.length > 0 && values.every((v) => /^-?\d+$/.test(v))) {
    return Number(selected);
  }
  return selected;
}

/** 回显：条件节点里可能存的是整数（如 NEW_HIGH.period=20），下拉 value 必须为字符串才能命中选项。 */
export function toEnumSelectValue(value: unknown): string | undefined {
  if (value === undefined || value === null || value === "") return undefined;
  return String(value);
}

export interface FloatFieldBounds {
  min?: number;
  max?: number;
  precision?: number;
}

/** 数值输入边界：按字段语义补齐 schema 未声明的边界与整数精度。 */
export function floatFieldBounds(
  nodeType: unknown,
  fieldName: string,
  field: Pick<AIFieldMeta, "ge" | "gt" | "le">,
): FloatFieldBounds {
  if (nodeType === "PCT_CHANGE" && fieldName === "threshold") {
    return { min: -100, max: 100 };
  }
  if (nodeType === "CONSEC_UP" && fieldName === "days") {
    return { min: 2, max: 20, precision: 0 };
  }
  return { min: field.ge ?? field.gt, max: field.le };
}

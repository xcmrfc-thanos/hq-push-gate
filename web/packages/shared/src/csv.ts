// CSV 导出与 Hook 模板预览纯函数（PC/H5 共用，无 DOM/网络依赖）。

/** CSV 列定义（单一规范形状） */
export interface CsvColumn<T = Record<string, unknown>> {
  key: string;
  label: string;
  value?: (row: T) => unknown;
}

/**
 * CSV 单元格转义：
 * 1. 防 CSV 公式注入：字符串以 = + - @ 开头时前置单引号（Excel 不执行公式）；
 * 2. 含逗号/双引号/换行时加双引号并将内部双引号翻倍。
 */
export function escapeCsvCell(value: unknown): string {
  if (value === null || value === undefined) return "";
  let text: string;
  if (typeof value === "string") {
    text = value;
  } else if (typeof value === "number" || typeof value === "boolean" || typeof value === "bigint") {
    text = String(value);
  } else {
    try {
      text = JSON.stringify(value) ?? "";
    } catch {
      text = String(value);
    }
  }
  if (typeof value === "string" && /^[=+\-@]/.test(text)) {
    text = `'${text}`;
  }
  if (/[",\r\n]/.test(text)) {
    text = `"${text.replace(/"/g, '""')}"`;
  }
  return text;
}

/** 行对象数组 → CSV 文本（带 UTF-8 BOM 兼容 Excel 直接打开）。 */
export function rowsToCsv<T extends object>(rows: readonly T[], columns: readonly CsvColumn<T>[]): string {
  const lines: string[] = [];
  lines.push(columns.map((c) => escapeCsvCell(c.label)).join(","));
  for (const row of rows) {
    const record = row as Record<string, unknown>;
    lines.push(columns.map((c) => escapeCsvCell(c.value ? c.value(row) : record[c.key])).join(","));
  }
  return `\uFEFF${lines.join("\n")}`;
}

/** 统一 12 个 Hook 模板变量清单（规则告警与策略雷达共用） */
export const HOOK_TEMPLATE_VARIABLES = [
  "event_type",
  "market",
  "trigger_time",
  "symbol",
  "name",
  "price",
  "pct",
  "title",
  "detail",
  "radar_name",
  "count",
  "symbols_text",
] as const;

export type HookTemplateVariable = (typeof HOOK_TEMPLATE_VARIABLES)[number];

/** 内置模拟行情样本（覆盖全部 12 个统一模板变量，便于离线预览） */
export const HOOK_TEMPLATE_SAMPLE: Readonly<Record<string, unknown>> = {
  event_type: "alert",
  market: "A_SHARE",
  trigger_time: "2026-01-01 10:30:00",
  symbol: "600519",
  name: "贵州茅台",
  price: 1688.0,
  pct: 3.25,
  title: "贵州茅台 涨幅 ≥ 3%",
  detail: "最新价 1688.00，涨幅 +3.25%",
  radar_name: "强势放量雷达",
  count: 1,
  symbols_text: "贵州茅台(600519) 1688.00 +3.25%",
  hit_reason: "涨幅 ≥ 3%",
};

function readSampleValue(sample: Record<string, unknown>, path: string): unknown {
  if (path in sample) return sample[path];
  let cur: unknown = sample;
  for (const part of path.split(".")) {
    if (typeof cur !== "object" || cur === null) return undefined;
    cur = (cur as Record<string, unknown>)[part];
  }
  return cur;
}

/**
 * Hook 模板实时预览：渲染 {{symbol}} / {{name}} / {{price}} 等 12 个统一占位符（纯内存，不请求后端）。
 * 缺失字段渲染为空串；对象值序列化为 JSON；支持 {{ key }} 空白与点路径。
 */
export function renderHookTemplatePreview(
  template: string,
  sample: Record<string, unknown> = HOOK_TEMPLATE_SAMPLE as Record<string, unknown>,
): string {
  if (typeof template !== "string") return "";
  return template.replace(
    /\{\{\{\s*([\w.]+)\s*\}\}\}|\{\{\s*([\w.]+)\s*\}\}/g,
    (_match, raw: string | undefined, escaped: string | undefined) => {
      const key = raw ?? escaped ?? "";
      const value = readSampleValue(sample, key);
      if (value === null || value === undefined) return "";
      if (typeof value === "string") return value;
      if (typeof value === "number" || typeof value === "boolean" || typeof value === "bigint") return String(value);
      try {
        return JSON.stringify(value);
      } catch {
        return String(value);
      }
    },
  );
}

// CSV 导出与 Hook 模板预览纯函数（PC/H5 共用，无 DOM/网络依赖）。

export type CsvColumn<T = Record<string, unknown>> =
  | string
  | {
      key: string;
      label?: string;
      header?: string;
      title?: string;
      value?: (row: T) => unknown;
    };

export type CsvColumns<T = Record<string, unknown>> = readonly CsvColumn<T>[] | Record<string, string>;

interface NormalizedColumn<T> {
  key: string;
  label: string;
  value?: (row: T) => unknown;
}

function normalizeColumns<T>(columns: CsvColumns<T>): NormalizedColumn<T>[] {
  if (Array.isArray(columns)) {
    return (columns as readonly CsvColumn<T>[]).map((col) => {
      if (typeof col === "string") return { key: col, label: col };
      return {
        key: col.key,
        label: col.label ?? col.header ?? col.title ?? col.key,
        value: col.value,
      };
    });
  }
  return Object.entries(columns as Record<string, string>).map(([key, label]) => ({ key, label }));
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
export function rowsToCsv<T extends object>(rows: readonly T[], columns: CsvColumns<T>): string {
  const cols = normalizeColumns<T>(columns);
  const lines: string[] = [];
  lines.push(cols.map((c) => escapeCsvCell(c.label)).join(","));
  for (const row of rows) {
    const record = row as Record<string, unknown>;
    lines.push(cols.map((c) => escapeCsvCell(c.value ? c.value(row) : record[c.key])).join(","));
  }
  return `\uFEFF${lines.join("\n")}`;
}

/** 内置模拟行情样本（与服务端 preview-template 的 sample 字段对齐，便于离线预览）。 */
export const HOOK_TEMPLATE_SAMPLE: Readonly<Record<string, unknown>> = {
  symbol: "600519",
  name: "贵州茅台",
  price: 1688.0,
  pct: 3.25,
  hit_reason: "涨幅 ≥ 3%",
  event_type: "alert",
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
 * Hook 模板实时预览：渲染 {{symbol}} / {{name}} / {{price}} 等占位符（纯内存，不请求后端）。
 * 缺失字段渲染为空串；对象值序列化为 JSON；支持 {{ key }} 空白与点路径。
 */
export function renderHookTemplatePreview(
  template: string,
  sample: Record<string, unknown> = HOOK_TEMPLATE_SAMPLE as Record<string, unknown>,
): string {
  if (typeof template !== "string") return "";
  return template.replace(
    /\{\{\{\s*([\w.]+)\s*\}\}\}|\{\{\s*([\w.]+)\s*\}\}/g,
    (_match, raw: string, escaped: string) => {
      const key = raw ?? escaped;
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

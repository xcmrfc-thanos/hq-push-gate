import type { ScreenFilters } from "@hq/shared";

/** PC 选股可视化筛选栏的 4 大板块（与共享 ScreenFilters.boards 契约一致）。 */
export const FILTER_BOARD_OPTIONS = [
  { value: "MAIN", label: "主板" },
  { value: "CHINEXT", label: "创业板" },
  { value: "STAR", label: "科创板" },
  { value: "BSE", label: "北交所" },
] as const;

export type FilterBoard = (typeof FILTER_BOARD_OPTIONS)[number]["value"];

/** 标签输入清理：去空白、去重、丢弃空串（行业/概念）。 */
export function normalizeTagValues(values: readonly string[] | undefined): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of values ?? []) {
    if (typeof raw !== "string") continue;
    const v = raw.trim();
    if (!v || seen.has(v)) continue;
    seen.add(v);
    out.push(v);
  }
  return out;
}

/** 逗号/空格分隔文本转标签（用于批量粘贴行业或概念）。 */
export function splitTagText(text: string): string[] {
  return normalizeTagValues(text.split(/[,，\s]+/));
}

/** 空值归一：false / 空数组 / 空串 / null 均从 filters 移除，保持与后端契约一致的稀疏形态。 */
export function setFilter(filters: ScreenFilters, key: keyof ScreenFilters, value: unknown): ScreenFilters {
  const next: ScreenFilters = { ...filters };
  const record = next as Record<string, unknown>;
  const empty =
    value === undefined ||
    value === null ||
    value === "" ||
    value === false ||
    (Array.isArray(value) && value.length === 0);
  if (empty) {
    delete record[key];
    return next;
  }
  if (Array.isArray(value)) {
    const list = normalizeTagValues(value.map((v) => String(v)));
    if (list.length === 0) {
      delete record[key];
      return next;
    }
    record[key] = list;
    return next;
  }
  record[key] = value;
  return next;
}

/** 当前生效过滤字段数量（用于筛选栏折叠态提示）。 */
export function countActiveFilters(filters: ScreenFilters): number {
  return Object.keys(filters).filter((key) => {
    const value = (filters as Record<string, unknown>)[key];
    if (value === undefined || value === null || value === "" || value === false) return false;
    return !(Array.isArray(value) && value.length === 0);
  }).length;
}

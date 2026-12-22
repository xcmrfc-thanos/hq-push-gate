import type { CondNode, ScreenFilters } from "@hq/shared";

/** 我的收藏方案：当前条件 + 过滤 + 排序，持久化在 localStorage 中一键复跑。 */
export interface ScreenerFavorite {
  id: string;
  name: string;
  condition: CondNode;
  filters?: ScreenFilters;
  sortBy: string;
  savedAt: number;
}

export const FAVORITES_STORAGE_KEY = "hq-pc-screener-favorites-v1";
export const MAX_FAVORITES = 20;

function defaultStorage(): Storage | undefined {
  try {
    return typeof localStorage === "undefined" ? undefined : localStorage;
  } catch {
    return undefined;
  }
}

function isFavorite(value: unknown): value is ScreenerFavorite {
  if (typeof value !== "object" || value === null) return false;
  const item = value as Record<string, unknown>;
  return (
    typeof item.id === "string" &&
    typeof item.name === "string" &&
    typeof item.sortBy === "string" &&
    typeof item.condition === "object" &&
    item.condition !== null &&
    typeof item.savedAt === "number"
  );
}

/** 读取收藏；损坏 JSON / 非数组 / 非法项安全降级为空或过滤，不阻塞页面。 */
export function loadFavorites(storage: Storage | undefined = defaultStorage()): ScreenerFavorite[] {
  if (!storage) return [];
  try {
    const raw = storage.getItem(FAVORITES_STORAGE_KEY);
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(isFavorite).slice(0, MAX_FAVORITES);
  } catch {
    return [];
  }
}

export function persistFavorites(
  favorites: readonly ScreenerFavorite[],
  storage: Storage | undefined = defaultStorage(),
): void {
  if (!storage) return;
  try {
    storage.setItem(FAVORITES_STORAGE_KEY, JSON.stringify(favorites.slice(0, MAX_FAVORITES)));
  } catch {
    // 存储配额满或隐私模式禁用：收藏失败不阻塞选股主流程
  }
}

function cloneCondition(condition: CondNode): CondNode {
  return JSON.parse(JSON.stringify(condition)) as CondNode;
}

function cloneFilters(filters: ScreenFilters): ScreenFilters {
  return JSON.parse(JSON.stringify(filters)) as ScreenFilters;
}

/** 收藏当前方案（置顶，最多 MAX_FAVORITES 条）；同名方案覆盖旧条目。 */
export function addFavorite(
  list: readonly ScreenerFavorite[],
  input: {
    name?: string;
    condition: CondNode;
    filters?: ScreenFilters;
    sortBy: string;
  },
  now = Date.now(),
): ScreenerFavorite[] {
  const name = (input.name ?? "").trim() || "我的选股方案";
  const hasFilters = input.filters && Object.keys(input.filters).length > 0;
  const item: ScreenerFavorite = {
    id: `fav-${now.toString(36)}-${Math.random().toString(36).slice(2, 7)}`,
    name,
    condition: cloneCondition(input.condition),
    ...(hasFilters ? { filters: cloneFilters(input.filters as ScreenFilters) } : {}),
    sortBy: input.sortBy,
    savedAt: now,
  };
  return [item, ...list.filter((f) => f.name !== name)].slice(0, MAX_FAVORITES);
}

export function removeFavorite(list: readonly ScreenerFavorite[], id: string): ScreenerFavorite[] {
  return list.filter((item) => item.id !== id);
}

import { create, type StoreApi, type UseBoundStore } from "zustand";
import { persist } from "zustand/middleware";

/** 自选分组：symbols 为统一标的键（如 "A_SHARE:600000"），PC 选股/行情与 H5 共享同一形态。 */
export interface WatchlistGroup {
  id: string;
  name: string;
  symbols: string[];
}

export interface WatchlistState {
  groups: WatchlistGroup[];
  activeGroupId: string;
  /** 向指定分组追加标的（去重、保序；分组不存在则忽略）。 */
  addSymbols: (groupId: string, symbols: readonly string[]) => void;
  /** 从指定分组移除标的（支持单条字符串；省略 symbols 时按活动分组移除首个参数字符串）。 */
  removeSymbols: (groupId: string, symbols?: readonly string[] | string) => void;
  /** 新建分组并切换为当前分组，返回新分组 id。 */
  createGroup: (name: string, symbols?: readonly string[]) => string;
  /** 删除分组；若删除的是当前分组则回落到剩余首个分组。 */
  deleteGroup: (groupId: string) => void;
  setActiveGroup: (groupId: string) => void;
  /** setActiveGroup 别名（便于消费方按 activeGroupId 命名调用）。 */
  setActiveGroupId: (groupId: string) => void;
}

export type WatchlistStore = UseBoundStore<StoreApi<WatchlistState>>;

export const WATCHLIST_STORAGE_KEY = "hq-watchlist";
export const DEFAULT_WATCHLIST_GROUP_ID = "default";
export const DEFAULT_WATCHLIST_GROUP_NAME = "默认分组";

let groupSeq = 0;

function nextGroupId(): string {
  groupSeq += 1;
  return `g-${Date.now().toString(36)}-${groupSeq}`;
}

function normalizeSymbols(symbols: readonly string[] | string | undefined): string[] {
  if (symbols === undefined) return [];
  const list = typeof symbols === "string" ? [symbols] : symbols;
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of list) {
    if (typeof raw !== "string") continue;
    const symbol = raw.trim();
    if (!symbol || seen.has(symbol)) continue;
    seen.add(symbol);
    out.push(symbol);
  }
  return out;
}

function defaultGroup(): WatchlistGroup {
  return { id: DEFAULT_WATCHLIST_GROUP_ID, name: DEFAULT_WATCHLIST_GROUP_NAME, symbols: [] };
}

/** 创建独立自选分组 store（可按 storageKey 隔离测试或多端）：持久化至 localStorage。 */
export function createWatchlistStore(storageKey = WATCHLIST_STORAGE_KEY): WatchlistStore {
  return create<WatchlistState>()(
    persist(
      (set) => ({
        groups: [defaultGroup()],
        activeGroupId: DEFAULT_WATCHLIST_GROUP_ID,
        addSymbols: (groupId, symbols) =>
          set((s) => {
            const idx = s.groups.findIndex((g) => g.id === groupId);
            if (idx < 0) return {};
            const incoming = normalizeSymbols(symbols);
            if (incoming.length === 0) return {};
            const group = s.groups[idx];
            if (!group) return {};
            const existing = new Set(group.symbols);
            const merged = [...group.symbols, ...incoming.filter((x) => !existing.has(x))];
            if (merged.length === group.symbols.length) return {};
            const groups = s.groups.map((g, i) => (i === idx ? { ...g, symbols: merged } : g));
            return { groups };
          }),
        removeSymbols: (groupId, symbols) =>
          set((s) => {
            let targetId = groupId;
            let list: string[];
            if (symbols === undefined) {
              targetId = s.activeGroupId;
              list = normalizeSymbols(groupId);
            } else {
              list = normalizeSymbols(symbols);
            }
            if (list.length === 0) return {};
            const idx = s.groups.findIndex((g) => g.id === targetId);
            if (idx < 0) return {};
            const group = s.groups[idx];
            if (!group) return {};
            const drop = new Set(list);
            const remaining = group.symbols.filter((x) => !drop.has(x));
            if (remaining.length === group.symbols.length) return {};
            const groups = s.groups.map((g, i) => (i === idx ? { ...g, symbols: remaining } : g));
            return { groups };
          }),
        createGroup: (name, symbols) => {
          const id = nextGroupId();
          const label = name.trim() || "新分组";
          const initial = normalizeSymbols(symbols);
          set((s) => ({
            groups: [...s.groups, { id, name: label, symbols: initial }],
            activeGroupId: id,
          }));
          return id;
        },
        deleteGroup: (groupId) =>
          set((s) => {
            const groups = s.groups.filter((g) => g.id !== groupId);
            if (groups.length === s.groups.length) return {};
            const activeGroupId = groups.some((g) => g.id === s.activeGroupId)
              ? s.activeGroupId
              : (groups[0]?.id ?? "");
            return { groups, activeGroupId };
          }),
        setActiveGroup: (groupId) =>
          set((s) => (s.groups.some((g) => g.id === groupId) ? { activeGroupId: groupId } : {})),
        setActiveGroupId: (groupId) =>
          set((s) => (s.groups.some((g) => g.id === groupId) ? { activeGroupId: groupId } : {})),
      }),
      {
        name: storageKey,
        partialize: (s) => ({ groups: s.groups, activeGroupId: s.activeGroupId }),
      },
    ),
  );
}

/** 全局共享自选分组 store（@hq/web-core 单例，PC/H5 所有自选入口统一经由它读写）。 */
export const watchlistStore: WatchlistStore = createWatchlistStore();

/** 兼容 hook 命名习惯的别名。 */
export const useWatchlistStore: WatchlistStore = watchlistStore;

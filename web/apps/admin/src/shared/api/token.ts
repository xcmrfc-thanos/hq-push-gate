import { create } from "zustand";
import { queryClient } from "./query-client";

const STORAGE_KEY = "hq-admin-token";

interface TokenState {
  token: string;
  setToken: (t: string) => void;
  clearToken: () => void;
}

function safeGetItem(key: string): string {
  try {
    return localStorage.getItem(key) ?? "";
  } catch {
    return "";
  }
}

function safeSetItem(key: string, value: string): void {
  try {
    localStorage.setItem(key, value);
  } catch {
    // 隐私模式或存储配额受限时忽略持久化失败，保留内存态令牌
  }
}

function safeRemoveItem(key: string): void {
  try {
    localStorage.removeItem(key);
  } catch {
    // 忽略存储受限异常
  }
}

/** X-Internal-Token（内网管理口令），所有 localStorage 访问均经异常保护。 */
export const useInternalToken = create<TokenState>((set) => ({
  token: safeGetItem(STORAGE_KEY),
  setToken: (token) => {
    safeSetItem(STORAGE_KEY, token);
    set({ token });
  },
  clearToken: () => {
    safeRemoveItem(STORAGE_KEY);
    set({ token: "" });
    queryClient.clear();
  },
}));

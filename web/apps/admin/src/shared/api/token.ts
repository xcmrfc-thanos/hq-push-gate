import { create } from "zustand";
import { queryClient } from "./query-client";

const STORAGE_KEY = "hq-admin-token"; // 沿用旧键：已保存的 token 升级后无需重填

interface TokenState {
  token: string;
  setToken: (t: string) => void;
  clearToken: () => void;
}

/** X-Internal-Token（内网管理口令）。原样字符串存 localStorage，兼容旧版本。 */
export const useInternalToken = create<TokenState>((set) => ({
  token: localStorage.getItem(STORAGE_KEY) ?? "",
  setToken: (token) => {
    localStorage.setItem(STORAGE_KEY, token);
    set({ token });
  },
  clearToken: () => {
    localStorage.removeItem(STORAGE_KEY);
    set({ token: "" });
    queryClient.clear();
  },
}));

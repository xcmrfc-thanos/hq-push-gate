import { create, type StoreApi, type UseBoundStore } from "zustand";
import { persist } from "zustand/middleware";

export interface SessionState {
  userId: number | null;
  accessToken: string | null;
  refreshToken: string | null;
  setSession: (s: { userId: number; accessToken: string; refreshToken: string }) => void;
  setTokens: (t: { accessToken: string; refreshToken?: string }) => void;
  clear: () => void;
}

export type SessionStore = UseBoundStore<StoreApi<SessionState>>;

/**
 * 会话 store：token 的唯一来源（ApiClient / WS 均从这里读，不各自缓存）。
 * 持久化到 localStorage（storageKey 按端区分）；refresh token 当前仍随响应体下发，
 * 改 httpOnly cookie 需 biz-service 配合（见 apps/README.md「已知风险」）。
 */
export function createSessionStore(storageKey: string): SessionStore {
  return create<SessionState>()(
    persist(
      (set) => ({
        userId: null,
        accessToken: null,
        refreshToken: null,
        setSession: ({ userId, accessToken, refreshToken }) => set({ userId, accessToken, refreshToken }),
        setTokens: ({ accessToken, refreshToken }) =>
          set((s) => ({ accessToken, refreshToken: refreshToken ?? s.refreshToken })),
        clear: () => set({ userId: null, accessToken: null, refreshToken: null }),
      }),
      {
        name: storageKey,
        partialize: (s) => ({ userId: s.userId, accessToken: s.accessToken, refreshToken: s.refreshToken }),
      },
    ),
  );
}

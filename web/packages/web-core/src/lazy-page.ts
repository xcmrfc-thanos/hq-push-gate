import { type ComponentType, lazy } from "react";

/**
 * 路由级懒加载（openmodel lazyRouteComponent 同款）：发版后旧 chunk 404 时整页刷新一次拿新清单，
 * sessionStorage 标记防止无限刷新。
 */
export function lazyPage<M extends Record<string, unknown>>(loader: () => Promise<M>, exportName: keyof M & string) {
  return lazy(async () => {
    const flag = `chunk-reload:${exportName}`;
    try {
      const mod = await loader();
      sessionStorage.removeItem(flag);
      return { default: mod[exportName] as ComponentType };
    } catch (err) {
      if (!sessionStorage.getItem(flag)) {
        sessionStorage.setItem(flag, "1");
        location.reload();
        return { default: (() => null) as ComponentType };
      }
      throw err;
    }
  });
}

import { useEffect, useRef } from "react";

/** Cloudflare Turnstile 显式渲染脚本。 */
const SCRIPT_ID = "cf-turnstile-script";
const SCRIPT_SRC = "https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit";

interface TurnstileApi {
  render(container: HTMLElement, options: Record<string, unknown>): string;
  remove(widgetId: string): void;
  reset(widgetId?: string): void;
}

declare global {
  interface Window {
    turnstile?: TurnstileApi;
  }
}

let loadPromise: Promise<void> | null = null;

/** 读取构建期注入的 Turnstile site key；未配置时返回空串（开发/自托管默认不启用）。 */
export function getTurnstileSiteKey(): string {
  return String(import.meta.env.VITE_TURNSTILE_SITE_KEY ?? "").trim();
}

/** 按需加载 Turnstile 脚本；已有 window.turnstile 时直接完成。 */
export function loadTurnstileScript(): Promise<void> {
  if (typeof window === "undefined" || typeof document === "undefined") return Promise.resolve();
  if (window.turnstile) return Promise.resolve();
  if (loadPromise) return loadPromise;

  loadPromise = new Promise<void>((resolve, reject) => {
    const existing = document.getElementById(SCRIPT_ID) as HTMLScriptElement | null;
    const script = existing ?? document.createElement("script");
    script.addEventListener("load", () => resolve(), { once: true });
    script.addEventListener(
      "error",
      () => {
        loadPromise = null;
        reject(new Error("Turnstile 脚本加载失败"));
      },
      { once: true },
    );
    if (!existing) {
      script.id = SCRIPT_ID;
      script.src = SCRIPT_SRC;
      script.async = true;
      script.defer = true;
      document.head.appendChild(script);
    }
  });
  return loadPromise;
}

export interface TurnstileWidgetProps {
  siteKey: string;
  onToken: (token: string) => void;
  onError?: () => void;
}

/** Cloudflare Turnstile 组件：仅当配置了 siteKey 时由调用方渲染。 */
export function TurnstileWidget({ siteKey, onToken, onError }: TurnstileWidgetProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const callbacksRef = useRef({ onToken, onError });

  useEffect(() => {
    callbacksRef.current = { onToken, onError };
  }, [onToken, onError]);

  useEffect(() => {
    let disposed = false;
    let widgetId: string | null = null;

    void loadTurnstileScript()
      .then(() => {
        if (disposed || !containerRef.current || !window.turnstile) return;
        widgetId = window.turnstile.render(containerRef.current, {
          sitekey: siteKey,
          callback: (token: string) => callbacksRef.current.onToken(token),
          "expired-callback": () => callbacksRef.current.onToken(""),
          "error-callback": () => {
            callbacksRef.current.onToken("");
            callbacksRef.current.onError?.();
          },
        });
      })
      .catch(() => {
        if (!disposed) callbacksRef.current.onError?.();
      });

    return () => {
      disposed = true;
      if (widgetId && window.turnstile) {
        try {
          window.turnstile.remove(widgetId);
        } catch {
          // 忽略清理异常
        }
      }
    };
  }, [siteKey]);

  return <div ref={containerRef} className="turnstile-widget" />;
}

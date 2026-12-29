import { useEffect, useRef, useState } from "react";

/** Cloudflare Turnstile 显式渲染脚本标识与地址。 */
const SCRIPT_ID = "cf-turnstile-script";
const SCRIPT_SRC = "https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit";

interface TurnstileRenderOptions {
  sitekey: string;
  action?: string;
  theme?: "light" | "dark" | "auto";
  size?: "normal" | "compact" | "flexible";
  callback?: (token: string) => void;
  "expired-callback"?: () => void;
  "error-callback"?: () => void;
}

export interface TurnstileApi {
  render(container: HTMLElement, options: TurnstileRenderOptions): string;
  remove(widgetId: string): void;
  reset?(widgetId?: string): void;
}

type TurnstileWindow = { turnstile?: TurnstileApi };

function getTurnstileApi(): TurnstileApi | undefined {
  if (typeof window === "undefined") return undefined;
  return (window as unknown as TurnstileWindow).turnstile;
}

let loadPromise: Promise<void> | null = null;

/** 读取构建期注入的 Turnstile site key；未配置时返回空串（开发/自托管默认不启用）。 */
export function getTurnstileSiteKey(): string {
  return String(import.meta.env.VITE_TURNSTILE_SITE_KEY ?? "").trim();
}

/**
 * 按需加载 Turnstile 官方脚本；已有 window.turnstile 时直接完成。
 * 加载失败时移除残留的失败 script 节点并重置 promise，避免后续重试陷入死锁。
 */
export function loadTurnstileScript(): Promise<void> {
  if (typeof window === "undefined" || typeof document === "undefined") return Promise.resolve();
  if (getTurnstileApi()) return Promise.resolve();
  if (loadPromise) return loadPromise;

  loadPromise = new Promise<void>((resolve, reject) => {
    const existing = document.getElementById(SCRIPT_ID) as HTMLScriptElement | null;
    const script = existing ?? document.createElement("script");
    const onLoad = () => {
      loadPromise = null;
      resolve();
    };
    const onError = () => {
      loadPromise = null;
      script.remove();
      reject(new Error("Turnstile script failed to load"));
    };
    script.addEventListener("load", onLoad, { once: true });
    script.addEventListener("error", onError, { once: true });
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
  action?: string;
  theme?: "light" | "dark" | "auto";
  size?: "normal" | "compact" | "flexible";
  className?: string;
  /** 加载/校验失败时的可见提示文案 */
  errorText?: string;
}

/** 共享 Cloudflare Turnstile 人机校验组件（PC/H5 共用）：支持主题配置与失败可见兜底提示。 */
export function TurnstileWidget({
  siteKey,
  onToken,
  onError,
  action,
  theme = "auto",
  size = "flexible",
  className = "turnstile-widget",
  errorText = "人机校验加载失败，请刷新页面重试",
}: TurnstileWidgetProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const callbacksRef = useRef({ onToken, onError });
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    callbacksRef.current = { onToken, onError };
  }, [onToken, onError]);

  useEffect(() => {
    let disposed = false;
    let widgetId: string | null = null;
    setFailed(false);

    const markFailed = () => {
      if (disposed) return;
      setFailed(true);
      callbacksRef.current.onToken("");
      callbacksRef.current.onError?.();
    };

    void loadTurnstileScript()
      .then(() => {
        const api = getTurnstileApi();
        if (disposed || !containerRef.current || !api) return;
        try {
          widgetId = api.render(containerRef.current, {
            sitekey: siteKey,
            action,
            theme,
            size,
            callback: (token: string) => {
              if (!disposed) {
                setFailed(false);
                callbacksRef.current.onToken(token);
              }
            },
            "expired-callback": () => {
              if (!disposed) callbacksRef.current.onToken("");
            },
            "error-callback": markFailed,
          });
        } catch {
          markFailed();
        }
      })
      .catch(markFailed);

    return () => {
      disposed = true;
      const api = getTurnstileApi();
      if (widgetId && api) {
        try {
          api.remove(widgetId);
        } catch {
          // 忽略组件卸载时的脚本清理异常
        }
      }
    };
  }, [siteKey, action, theme, size]);

  return (
    <div className={className}>
      <div ref={containerRef} />
      {failed && (
        <div role="alert" style={{ fontSize: 12, color: "#cf1322", marginTop: 4 }}>
          {errorText}
        </div>
      )}
    </div>
  );
}

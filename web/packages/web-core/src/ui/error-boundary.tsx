import { Component, type CSSProperties, type ErrorInfo, type ReactNode } from "react";

export interface ErrorBoundaryFallbackProps {
  error: Error;
  reset: () => void;
  reload: () => void;
}

export interface ErrorBoundaryProps {
  children: ReactNode;
  /** 可选自定义兜底视图（支持静态节点或渲染函数） */
  fallback?: ReactNode | ((props: ErrorBoundaryFallbackProps) => ReactNode);
  /** 默认兜底标题 */
  title?: string;
  /** 默认兜底说明文案 */
  description?: string;
  /** 重试按钮文案 */
  retryText?: string;
  /** 刷新页面按钮文案 */
  reloadText?: string;
  /** 是否展示重试按钮（默认 true） */
  showRetry?: boolean;
  /** 是否展示刷新页面按钮（默认 true） */
  showReload?: boolean;
  /** 捕获渲染异常时的可选回调 */
  onError?: (error: Error, info: ErrorInfo) => void;
  /** 点击重试后的可选回调 */
  onReset?: () => void;
}

interface ErrorBoundaryState {
  error: Error | null;
}

const CONTAINER_STYLE: CSSProperties = {
  display: "flex",
  flexDirection: "column",
  alignItems: "center",
  justifyContent: "center",
  minHeight: "240px",
  padding: "32px 20px",
  textAlign: "center",
  fontFamily: "system-ui, -apple-system, BlinkMacSystemFont, sans-serif",
};

const TITLE_STYLE: CSSProperties = {
  margin: "0 0 8px",
  fontSize: "18px",
  fontWeight: 600,
  color: "#1f2937",
};

const DESC_STYLE: CSSProperties = {
  margin: "0 0 20px",
  maxWidth: "420px",
  fontSize: "14px",
  lineHeight: 1.6,
  color: "#6b7280",
};

const ACTIONS_STYLE: CSSProperties = {
  display: "flex",
  gap: "12px",
  flexWrap: "wrap",
  justifyContent: "center",
};

const PRIMARY_BTN_STYLE: CSSProperties = {
  padding: "8px 18px",
  fontSize: "14px",
  fontWeight: 500,
  color: "#ffffff",
  backgroundColor: "#1677ff",
  border: "1px solid #1677ff",
  borderRadius: "6px",
  cursor: "pointer",
};

const SECONDARY_BTN_STYLE: CSSProperties = {
  padding: "8px 18px",
  fontSize: "14px",
  fontWeight: 500,
  color: "#374151",
  backgroundColor: "#ffffff",
  border: "1px solid #d1d5db",
  borderRadius: "6px",
  cursor: "pointer",
};

/** 通用 React 渲染错误边界（PC / H5 / Admin 共用，无 UI 库强耦合）：捕获子树异常并支持重试/刷新恢复。 */
export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  override state: ErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { error };
  }

  override componentDidCatch(error: Error, info: ErrorInfo): void {
    if (import.meta.env?.DEV) {
      console.error("[ErrorBoundary]", error, info.componentStack);
    }
    this.props.onError?.(error, info);
  }

  private readonly reset = (): void => {
    this.setState({ error: null });
    this.props.onReset?.();
  };

  private readonly reload = (): void => {
    this.setState({ error: null });
    if (typeof location !== "undefined" && typeof location.reload === "function") {
      location.reload();
    }
  };

  override render(): ReactNode {
    const { error } = this.state;
    if (!error) return this.props.children;

    const {
      fallback,
      title = "页面渲染异常",
      description = "可点击重试恢复视图，若问题持续请刷新页面。",
      retryText = "重试",
      reloadText = "刷新页面",
      showRetry = true,
      showReload = true,
    } = this.props;

    if (typeof fallback === "function") {
      return fallback({ error, reset: this.reset, reload: this.reload });
    }
    if (fallback !== undefined) {
      return fallback;
    }

    return (
      <div role="alert" style={CONTAINER_STYLE}>
        <h2 style={TITLE_STYLE}>{title}</h2>
        {description ? <p style={DESC_STYLE}>{description}</p> : null}
        <div style={ACTIONS_STYLE}>
          {showRetry ? (
            <button type="button" style={PRIMARY_BTN_STYLE} onClick={this.reset}>
              {retryText}
            </button>
          ) : null}
          {showReload ? (
            <button type="button" style={showRetry ? SECONDARY_BTN_STYLE : PRIMARY_BTN_STYLE} onClick={this.reload}>
              {reloadText}
            </button>
          ) : null}
        </div>
      </div>
    );
  }
}

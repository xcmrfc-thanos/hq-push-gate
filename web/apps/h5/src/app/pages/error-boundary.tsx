import { Button, ErrorBlock } from "antd-mobile";
import { Component, type ErrorInfo, type ReactNode } from "react";

interface ErrorBoundaryProps {
  children: ReactNode;
}

interface ErrorBoundaryState {
  hasError: boolean;
}

/** React 渲染异常兜底边界：捕获路由子树内未处理的同步渲染错误，避免整页白屏。 */
export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  override state: ErrorBoundaryState = { hasError: false };

  static getDerivedStateFromError(): ErrorBoundaryState {
    return { hasError: true };
  }

  override componentDidCatch(error: Error, info: ErrorInfo): void {
    if (import.meta.env.DEV) {
      console.error("[H5 ErrorBoundary]", error, info.componentStack);
    }
  }

  private readonly handleReload = (): void => {
    this.setState({ hasError: false });
    location.reload();
  };

  override render(): ReactNode {
    if (this.state.hasError) {
      return (
        <ErrorBlock fullPage status="default" title="页面加载异常" description="请刷新页面后重试">
          <Button color="primary" onClick={this.handleReload}>
            刷新页面
          </Button>
        </ErrorBlock>
      );
    }
    return this.props.children;
  }
}

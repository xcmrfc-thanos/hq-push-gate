import { Button, Result, Space } from "antd";
import { Component, type ErrorInfo, type ReactNode } from "react";

export interface ErrorBoundaryProps {
  children: ReactNode;
  /** 可选自定义兜底视图 */
  fallback?: ReactNode;
}

interface ErrorBoundaryState {
  error: Error | null;
}

/** React 渲染错误边界：捕获子树未处理异常，展示可恢复错误页避免整页白屏。 */
export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  override state: ErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { error };
  }

  override componentDidCatch(error: Error, info: ErrorInfo): void {
    if (import.meta.env.DEV) {
      console.error("[ErrorBoundary]", error, info.componentStack);
    }
  }

  private readonly reset = () => {
    this.setState({ error: null });
  };

  override render(): ReactNode {
    if (this.state.error) {
      if (this.props.fallback) return this.props.fallback;
      return (
        <Result
          status="error"
          title="页面渲染异常"
          subTitle="可点击重试恢复视图，若问题持续请刷新页面或联系管理员。"
          extra={
            <Space>
              <Button type="primary" onClick={this.reset}>
                重试
              </Button>
              <Button onClick={() => location.reload()}>刷新页面</Button>
            </Space>
          }
        />
      );
    }
    return this.props.children;
  }
}

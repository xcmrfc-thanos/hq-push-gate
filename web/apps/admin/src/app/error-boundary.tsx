import { Button, Result } from "antd";
import { Component, type ErrorInfo, type ReactNode } from "react";

interface ErrorBoundaryProps {
  children: ReactNode;
}

interface ErrorBoundaryState {
  hasError: boolean;
}

/** React 渲染异常兜底边界：捕获管理台子树未处理错误并给出刷新入口。 */
export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  override state: ErrorBoundaryState = { hasError: false };

  static getDerivedStateFromError(): ErrorBoundaryState {
    return { hasError: true };
  }

  override componentDidCatch(error: Error, info: ErrorInfo): void {
    if (import.meta.env.DEV) {
      console.error("[Admin ErrorBoundary]", error, info.componentStack);
    }
  }

  private readonly handleReload = (): void => {
    this.setState({ hasError: false });
    location.reload();
  };

  override render(): ReactNode {
    if (this.state.hasError) {
      return (
        <Result
          status="error"
          title="页面渲染异常"
          subTitle="请刷新页面重试；若问题持续，请检查控制台日志或后端接口状态。"
          extra={
            <Button type="primary" onClick={this.handleReload}>
              刷新页面
            </Button>
          }
        />
      );
    }
    return this.props.children;
  }
}

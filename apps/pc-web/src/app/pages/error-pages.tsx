import { Button, Result } from "antd";
import { useNavigate, useRouteError } from "react-router-dom";

export function NotFoundPage() {
  const nav = useNavigate();
  return (
    <Result
      status="404"
      title="页面不存在"
      extra={
        <Button type="primary" onClick={() => nav("/")}>
          返回首页
        </Button>
      }
    />
  );
}

/** 路由级错误边界：渲染异常时显示可刷新的错误页，而不是白屏。 */
export function ErrorPage() {
  const error = useRouteError();
  if (import.meta.env.DEV) console.error(error);
  return (
    <Result
      status="error"
      title="页面出错了"
      subTitle="可刷新重试；问题持续请联系管理员"
      extra={
        <Button type="primary" onClick={() => location.reload()}>
          刷新
        </Button>
      }
    />
  );
}

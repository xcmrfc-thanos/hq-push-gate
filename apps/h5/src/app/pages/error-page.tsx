import { Button, ErrorBlock } from "antd-mobile";
import { useRouteError } from "react-router-dom";

export function ErrorPage() {
  const error = useRouteError();
  if (import.meta.env.DEV) console.error(error);
  return (
    <ErrorBlock fullPage status="default" title="页面出错了" description="可刷新重试">
      <Button color="primary" onClick={() => location.reload()}>
        刷新
      </Button>
    </ErrorBlock>
  );
}

import { errorMessage } from "@hq/web-core";
import { Alert, Button } from "antd";

export interface QueryErrorAlertProps {
  title: string;
  error: unknown;
  onRetry?: () => void;
  retrying?: boolean;
}

/** 查询/请求失败统一错误提示条：禁止静默空表，附带显式重试按钮。 */
export function QueryErrorAlert({ title, error, onRetry, retrying }: QueryErrorAlertProps) {
  return (
    <Alert
      type="error"
      showIcon
      title={title}
      description={errorMessage(error)}
      style={{ marginBottom: 12 }}
      action={
        onRetry ? (
          <Button size="small" danger loading={retrying} onClick={onRetry}>
            重试
          </Button>
        ) : undefined
      }
    />
  );
}

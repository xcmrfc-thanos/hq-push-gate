import { Button, Card, Form, Input, InputNumber, Select, Typography } from "antd";
import { useNotify } from "@/shared/ui/notify";
import { QueryErrorAlert } from "@/shared/ui/query-error-alert";
import { type GrantPlanReq, useGrantPlan } from "../api/commerce";

interface GrantForm {
  userId: string;
  planType: string;
  expireTime?: number;
}

export function CommerceTab() {
  const notify = useNotify();
  const grant = useGrantPlan();
  const [form] = Form.useForm<GrantForm>();

  const submit = (v: GrantForm) => {
    const payload: GrantPlanReq = {
      userId: v.userId.trim(),
      planType: v.planType,
      expireTime: v.expireTime ?? undefined,
    };
    grant.mutate(payload, {
      onSuccess: () => {
        notify.success("套餐已发放并写入审计日志");
        form.resetFields();
      },
      onError: notify.error,
    });
  };

  const retryGrant = () => {
    if (!grant.variables) return;
    grant.mutate(grant.variables, {
      onSuccess: () => {
        notify.success("套餐已发放并写入审计日志");
        form.resetFields();
      },
      onError: notify.error,
    });
  };

  return (
    <Card title="套餐发放（审计留痕）">
      {grant.isError && (
        <QueryErrorAlert
          title="套餐发放失败"
          error={grant.error}
          retrying={grant.isPending}
          onRetry={grant.variables ? retryGrant : undefined}
        />
      )}
      <Form<GrantForm> form={form} layout="inline" onFinish={submit} initialValues={{ planType: "vip1" }}>
        <Form.Item name="userId" rules={[{ required: true, message: "请输入用户 ID" }]}>
          <Input placeholder="用户 UUID" />
        </Form.Item>
        <Form.Item name="planType">
          <Select
            style={{ width: 130 }}
            options={[{ value: "free" }, { value: "vip1" }, { value: "vip2" }, { value: "vip3" }]}
          />
        </Form.Item>
        <Form.Item name="expireTime">
          <InputNumber placeholder="过期时间戳(ms，可空)" style={{ width: 220 }} min={0} />
        </Form.Item>
        <Form.Item>
          <Button type="primary" htmlType="submit" loading={grant.isPending}>
            发放
          </Button>
        </Form.Item>
      </Form>
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        档位配额：free 5/20（无短信）· vip1 10/50 · vip2 20/100 · vip3 50/300（含短信）。
      </Typography.Text>
    </Card>
  );
}

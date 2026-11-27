import { Button, Card, Form, InputNumber, Select, Typography } from "antd";
import { useNotify } from "@/shared/ui/notify";
import { useGrantPlan } from "../api/commerce";

interface GrantForm {
  userId: number;
  planType: string;
  expireTime?: number;
}

export function CommerceTab() {
  const notify = useNotify();
  const grant = useGrantPlan();
  const [form] = Form.useForm<GrantForm>();

  const submit = (v: GrantForm) =>
    grant.mutate(
      { userId: Number(v.userId), planType: v.planType, expireTime: v.expireTime ?? undefined, operator: "admin-ui" },
      {
        onSuccess: () => {
          notify.success("套餐已发放（admin_audit_log 留痕）");
          form.resetFields();
        },
        onError: notify.error,
      },
    );

  return (
    <Card title="套餐发放（/api/v1/admin/commerce/grant，X-Internal-Token + 审计）">
      <Form<GrantForm> form={form} layout="inline" onFinish={submit} initialValues={{ planType: "vip1" }}>
        <Form.Item name="userId" rules={[{ required: true, message: "用户 ID" }]}>
          <InputNumber placeholder="用户 ID" min={1} />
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
        档位（docs/10 §3.1）：free 5/20 无短信 · vip1 10/50 · vip2 20/100 · vip3
        50/300（短信）。用户自助绑定：/api/v1/me/bindings/email、/bindings/phone、/bindings/webhooks（JWT）。
      </Typography.Text>
    </Card>
  );
}

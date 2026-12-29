import { Button, Card, Form, Input, Select, Space } from "antd";
import { useNotify } from "@/shared/ui/notify";
import { type SmsConfigReq, useChannels, usePutSms } from "../api/channels";
import { ChannelTable } from "./channel-table";

type SmsForm = Omit<SmsConfigReq, "enabled">;

export function SmsTab() {
  const notify = useNotify();
  const channels = useChannels();
  const putSms = usePutSms();

  const submit = (v: SmsForm) =>
    putSms.mutate(
      { ...v, enabled: true },
      { onSuccess: () => notify.success("已保存并热生效"), onError: notify.error },
    );

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      <ChannelTable rows={(channels.data ?? []).filter((r) => r.channel === "sms")} loading={channels.isPending} />
      <Card title="配置短信服务商（当前支持 aliyun；tencent/volc/baidu 预留扩展）">
        <Form<SmsForm>
          layout="inline"
          onFinish={submit}
          style={{ rowGap: 8 }}
          initialValues={{ provider: "aliyun", name: "default" }}
        >
          <Form.Item name="name" rules={[{ required: true }]}>
            <Input placeholder="渠道名 default" />
          </Form.Item>
          <Form.Item name="provider">
            <Select
              style={{ width: 120 }}
              options={["aliyun", "tencent", "volc", "baidu"].map((v) => ({ value: v }))}
            />
          </Form.Item>
          <Form.Item name="endpoint">
            <Input placeholder="接入端点（可选）" style={{ width: 220 }} />
          </Form.Item>
          <Form.Item name="ak_id" rules={[{ required: true }]}>
            <Input.Password placeholder="AccessKey ID" style={{ width: 200 }} />
          </Form.Item>
          <Form.Item name="ak_secret" rules={[{ required: true }]}>
            <Input.Password placeholder="AccessKey Secret" style={{ width: 200 }} />
          </Form.Item>
          <Form.Item name="sign" rules={[{ required: true }]}>
            <Input placeholder="短信签名" style={{ width: 140 }} />
          </Form.Item>
          <Form.Item name="template" rules={[{ required: true }]}>
            <Input placeholder="模板 code" style={{ width: 160 }} />
          </Form.Item>
          <Form.Item>
            <Button type="primary" htmlType="submit" loading={putSms.isPending}>
              保存
            </Button>
          </Form.Item>
        </Form>
      </Card>
    </Space>
  );
}

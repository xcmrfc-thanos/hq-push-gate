import { Button, Card, Form, Input, InputNumber, Select, Space } from "antd";
import { useState } from "react";
import { useNotify } from "@/shared/ui/notify";
import { type MailConfigReq, useChannels, usePutMail, useTestMail } from "../api/channels";
import { ChannelTable } from "./channel-table";

type MailForm = Omit<MailConfigReq, "enabled">;

export function MailTab() {
  const notify = useNotify();
  const channels = useChannels();
  const putMail = usePutMail();
  const testMail = useTestMail();
  const [form] = Form.useForm<MailForm>();
  // 原实现从表单读 test_to，但输入框不在表单内 → 永远提示「先填测试收件邮箱」；改为受控状态
  const [testTo, setTestTo] = useState("");

  const submit = (v: MailForm) =>
    putMail.mutate(
      { ...v, port: Number(v.port), enabled: true },
      { onSuccess: () => notify.success("已保存并热生效（30s 内回源）"), onError: notify.error },
    );

  const sendTest = () => {
    const to = testTo.trim();
    if (!to) return notify.warning("先填测试收件邮箱");
    testMail.mutate(to, { onSuccess: () => notify.success("测试邮件已发送"), onError: notify.error });
  };

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      <ChannelTable rows={(channels.data ?? []).filter((r) => r.channel === "mail")} loading={channels.isPending} />
      <Card title="配置 SMTP（QQ/163：host=smtp.qq.com|smtp.163.com，port=465，password=授权码；企业：smtpdm.aliyun.com 等）">
        <Form<MailForm>
          form={form}
          layout="inline"
          onFinish={submit}
          style={{ rowGap: 8 }}
          initialValues={{ port: 465, tls_mode: "ssl", name: "default" }}
        >
          <Form.Item name="name" rules={[{ required: true }]}>
            <Input placeholder="渠道名 default" />
          </Form.Item>
          <Form.Item name="host" rules={[{ required: true }]}>
            <Input placeholder="smtp.qq.com" style={{ width: 180 }} />
          </Form.Item>
          <Form.Item name="port" rules={[{ required: true }]}>
            <InputNumber placeholder="465" min={1} max={65535} />
          </Form.Item>
          <Form.Item name="tls_mode">
            <Select style={{ width: 110 }} options={[{ value: "ssl" }, { value: "starttls" }, { value: "plain" }]} />
          </Form.Item>
          <Form.Item name="username" rules={[{ required: true }]}>
            <Input placeholder="发信账号" style={{ width: 200 }} />
          </Form.Item>
          <Form.Item name="password" rules={[{ required: true }]}>
            <Input.Password placeholder="密码/授权码" style={{ width: 180 }} />
          </Form.Item>
          <Form.Item name="sender" rules={[{ required: true }]}>
            <Input placeholder="显示发件人" style={{ width: 200 }} />
          </Form.Item>
          <Form.Item>
            <Button type="primary" htmlType="submit" loading={putMail.isPending}>
              保存
            </Button>
          </Form.Item>
        </Form>
        <Space.Compact style={{ marginTop: 12 }}>
          <Input
            type="email"
            placeholder="测试收件邮箱"
            style={{ width: 260 }}
            value={testTo}
            onChange={(e) => setTestTo(e.target.value)}
            onPressEnter={sendTest}
          />
          <Button loading={testMail.isPending} onClick={sendTest}>
            发送测试邮件
          </Button>
        </Space.Compact>
      </Card>
    </Space>
  );
}

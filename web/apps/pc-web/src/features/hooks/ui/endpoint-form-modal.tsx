import type { WebhookEndpoint } from "@hq/shared";
import { Checkbox, Form, type FormInstance, Input, Modal, Select, Space, Switch, Typography } from "antd";
import {
  BATCH_WINDOW_OPTIONS,
  type EndpointFormValues,
  HOOK_TEMPLATE_VARS_HELP,
  QUIET_HOURS_TZ_OPTIONS,
  validateQuietHoursClock,
} from "../lib/forms";
import { HookTemplatePreviewPanel } from "./hook-template-preview";

export interface EndpointFormModalProps {
  form: FormInstance<EndpointFormValues>;
  editing: WebhookEndpoint | null;
  open: boolean;
  confirmLoading: boolean;
  onCancel: () => void;
  onFinish: (values: EndpointFormValues) => void;
}

/** 新增/编辑 Hook 端点弹窗：含自定义模板实时预览、静默时段与短窗口聚合配置。 */
export function EndpointFormModal({ form, editing, open, confirmLoading, onCancel, onFinish }: EndpointFormModalProps) {
  const watchedEndpointType = Form.useWatch("endpointType", form) ?? "webhook";
  const watchedTemplateBody = Form.useWatch("templateBody", form) ?? "";
  const quietHoursEnabled = Form.useWatch("quietHoursEnabled", form) === true;

  return (
    <Modal
      title={editing ? `编辑端点 · ${editing.name}` : "新增 Hook 端点"}
      open={open}
      onCancel={onCancel}
      onOk={() => form.submit()}
      confirmLoading={confirmLoading}
      width={680}
    >
      <Form<EndpointFormValues> form={form} layout="vertical" onFinish={onFinish}>
        <Form.Item name="name" label="端点名称" rules={[{ required: true, message: "请输入端点名称" }]}>
          <Input maxLength={64} placeholder="如：主升浪飞书群 / 本地量化 Webhook" />
        </Form.Item>
        <Form.Item name="endpointType" label="端点类型" rules={[{ required: true }]}>
          <Select
            options={[
              { value: "webhook", label: "HTTPS Webhook（HMAC-SHA256 v2 签名）" },
              { value: "feishu", label: "飞书群机器人" },
              { value: "dd", label: "钉钉群机器人" },
              { value: "wecom", label: "企业微信群机器人（Markdown）" },
            ]}
          />
        </Form.Item>
        <Form.Item
          name="url"
          label="HTTPS 目标地址"
          rules={[{ required: true, pattern: /^https:\/\//, message: "必须以 https:// 开头" }]}
        >
          <Input maxLength={512} placeholder="https://..." />
        </Form.Item>
        <Form.Item name="secret" label="签名密钥（可选，服务端密文保存；编辑留空则不修改）">
          <Input.Password placeholder="Webhook HMAC Secret 或飞书/钉钉加签密钥" />
        </Form.Item>
        {editing && (
          <Form.Item
            name="clearSecret"
            label="清除密钥"
            valuePropName="checked"
            extra="勾选后保存将清除服务端已保存的签名或加签密钥"
          >
            <Checkbox>清除已保存密钥</Checkbox>
          </Form.Item>
        )}
        <Form.Item name="templateBody" label="自定义消息/Payload 模板（可选）" extra={HOOK_TEMPLATE_VARS_HELP}>
          <Input.TextArea
            rows={4}
            maxLength={4000}
            placeholder={"【{{radar_name}}】{{trigger_time}} 命中 {{count}} 只：\n{{symbols_text}}"}
          />
        </Form.Item>
        <Form.Item label="Webhook 模板实时预览">
          <HookTemplatePreviewPanel endpointType={watchedEndpointType} templateBody={watchedTemplateBody} />
        </Form.Item>
        <Typography.Text strong>静默时段（Quiet Hours DND）</Typography.Text>
        <Form.Item
          name="quietHoursEnabled"
          label="启用静默时段"
          valuePropName="checked"
          extra="静默期内仅跳过该端点的外部推送，其余端点不受影响；支持跨午夜如 22:00 至次日 08:00"
        >
          <Switch />
        </Form.Item>
        {quietHoursEnabled && (
          <Space size={12} wrap align="start">
            <Form.Item
              name="quietHoursStart"
              label="静默开始时间"
              rules={[
                {
                  validator: async (_, value?: string) => {
                    if (!form.getFieldValue("quietHoursEnabled")) return;
                    const err = validateQuietHoursClock(value);
                    if (err) throw new Error(err);
                  },
                },
              ]}
            >
              <Input maxLength={5} placeholder="22:00" style={{ width: 120 }} />
            </Form.Item>
            <Form.Item
              name="quietHoursEnd"
              label="静默结束时间"
              rules={[
                {
                  validator: async (_, value?: string) => {
                    if (!form.getFieldValue("quietHoursEnabled")) return;
                    const err = validateQuietHoursClock(value);
                    if (err) throw new Error(err);
                  },
                },
              ]}
            >
              <Input maxLength={5} placeholder="08:00" style={{ width: 120 }} />
            </Form.Item>
            <Form.Item name="quietHoursTz" label="静默时区" rules={[{ required: true, message: "请选择时区" }]}>
              <Select showSearch style={{ width: 210 }} options={QUIET_HOURS_TZ_OPTIONS} />
            </Form.Item>
          </Space>
        )}
        <Form.Item
          name="batchWindowSec"
          label="短窗口聚合秒数（Batch Digest）"
          extra="窗口内发往同一端点的多条告警合并为一条推送；0 表示即时推送不聚合"
        >
          <Select style={{ width: 220 }} options={BATCH_WINDOW_OPTIONS} />
        </Form.Item>
        <Space size={24}>
          <Form.Item name="tradingHoursOnly" label="仅交易时段推送" valuePropName="checked">
            <Switch />
          </Form.Item>
          {editing && (
            <Form.Item name="enabled" label="启用状态" valuePropName="checked">
              <Switch />
            </Form.Item>
          )}
        </Space>
      </Form>
    </Modal>
  );
}

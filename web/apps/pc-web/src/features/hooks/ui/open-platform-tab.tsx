import { errorMessage } from "@hq/web-core";
import {
  Button,
  Card,
  Descriptions,
  Empty,
  Form,
  Input,
  Modal,
  Popconfirm,
  Select,
  Space,
  Spin,
  Typography,
} from "antd";
import { validateHttpsHookUrl } from "../lib/forms";
import { useOpenPlatformTab } from "../model/use-open-platform-tab";

/** 开放平台 AK/SK 与默认开发者 Webhook 配置页（所有 IM/Webhook 投递均已统一至多端点管理）。 */
export function OpenPlatformTab() {
  const ctrl = useOpenPlatformTab();
  const { cfg, devCfg } = ctrl;

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      <Card
        title="开放平台 AK/SK 与默认开发者 Webhook"
        extra={
          cfg && (
            <Space>
              <Button size="small" type="primary" ghost loading={ctrl.testing} onClick={ctrl.onTestPing}>
                发送测试事件 (Test Ping)
              </Button>
              <Popconfirm title="轮换后旧 app_secret 立即失效，确认继续？" onConfirm={ctrl.onRotateSecret}>
                <Button size="small" loading={ctrl.rotating}>
                  轮换 Secret
                </Button>
              </Popconfirm>
            </Space>
          )
        }
      >
        {devCfg.isPending ? (
          <Space>
            <Spin size="small" />
            <Typography.Text type="secondary">加载开放平台配置...</Typography.Text>
          </Space>
        ) : devCfg.isError && !ctrl.notActivated ? (
          <Empty description={`开放平台配置加载失败：${errorMessage(devCfg.error)}`}>
            <Button onClick={() => void devCfg.refetch()} loading={devCfg.isFetching}>
              重试
            </Button>
          </Empty>
        ) : !cfg ? (
          <Space orientation="vertical" size="middle">
            <Typography.Text strong>未开通 AK/SK</Typography.Text>
            <Typography.Text type="secondary">
              尚未创建开发者接入凭据。创建后可使用 `/open/v1/*` 开放订阅 API，并接收带 `X-Hook-Sign`（HMAC-SHA256
              v2）签名的 Webhook 推送。
            </Typography.Text>
            <Button type="primary" loading={ctrl.creating} onClick={ctrl.onCreateCredentials}>
              创建接入凭据（AK/SK）
            </Button>
          </Space>
        ) : (
          <Space orientation="vertical" size="middle" style={{ width: "100%" }}>
            <Descriptions size="small" column={2} bordered>
              <Descriptions.Item label="Access Key">
                <Typography.Text copyable>{cfg.access_key}</Typography.Text>
              </Descriptions.Item>
              <Descriptions.Item label="App Secret（脱敏）">{cfg.app_secret}</Descriptions.Item>
              <Descriptions.Item label="推送模式">{cfg.push_mode}</Descriptions.Item>
              <Descriptions.Item label="Webhook URL">{cfg.hook_url || "未配置"}</Descriptions.Item>
            </Descriptions>

            <Form
              form={ctrl.pushForm}
              layout="inline"
              initialValues={{ pushMode: cfg.push_mode, hookUrl: cfg.hook_url }}
              onFinish={ctrl.onSavePush}
            >
              <Form.Item name="pushMode" label="推送模式" rules={[{ required: true }]}>
                <Select
                  style={{ width: 130 }}
                  options={[
                    { value: "webhook", label: "Webhook" },
                    { value: "ws", label: "WebSocket" },
                  ]}
                />
              </Form.Item>
              <Form.Item
                name="hookUrl"
                label="HTTPS 回调地址"
                style={{ minWidth: 360 }}
                rules={[
                  {
                    validator: async (_, v?: string) => {
                      const err = validateHttpsHookUrl(v, ctrl.pushForm.getFieldValue("pushMode"));
                      if (err) throw new Error(err);
                    },
                  },
                ]}
              >
                <Input placeholder="https://your-service.example.com/hooks/hq" />
              </Form.Item>
              <Form.Item>
                <Button type="primary" htmlType="submit" loading={ctrl.savingPush}>
                  保存推送配置
                </Button>
              </Form.Item>
            </Form>
          </Space>
        )}
      </Card>

      <Modal
        title="请妥善保存 App Secret（仅展示一次）"
        open={ctrl.issuedSecret !== null}
        onOk={() => ctrl.setIssuedSecret(null)}
        onCancel={() => ctrl.setIssuedSecret(null)}
        cancelButtonProps={{ style: { display: "none" } }}
      >
        {ctrl.issuedSecret && (
          <Descriptions column={1} size="small" bordered>
            <Descriptions.Item label="Access Key">
              <Typography.Text copyable>{ctrl.issuedSecret.ak}</Typography.Text>
            </Descriptions.Item>
            <Descriptions.Item label="App Secret">
              <Typography.Text copyable strong>
                {ctrl.issuedSecret.sk}
              </Typography.Text>
            </Descriptions.Item>
          </Descriptions>
        )}
      </Modal>
    </Space>
  );
}

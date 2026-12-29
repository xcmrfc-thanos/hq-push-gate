import { Button, Card, Form, Input, InputNumber, Select, Space, Table, Typography } from "antd";
import { useNotify } from "@/shared/ui/notify";
import { QueryErrorAlert } from "@/shared/ui/query-error-alert";
import {
  type LlmModel,
  type LlmProvider,
  type NewModel,
  type NewProvider,
  useCreateModel,
  useCreateProvider,
  useLlmCatalog,
  useToggleModel,
  useToggleProvider,
} from "../api/llm";

export function LlmTab() {
  const notify = useNotify();
  const catalog = useLlmCatalog();
  const createProvider = useCreateProvider();
  const createModel = useCreateModel();
  const toggleProvider = useToggleProvider();
  const toggleModel = useToggleModel();
  const [pForm] = Form.useForm<NewProvider>();
  const [mForm] = Form.useForm<NewModel>();
  const providers = catalog.data?.providers ?? [];
  const models = catalog.data?.models ?? [];

  const addProvider = (v: NewProvider) =>
    createProvider.mutate(v, {
      onSuccess: () => {
        notify.success("提供商已加密入库");
        pForm.resetFields();
      },
      onError: notify.error,
    });

  const addModel = (v: NewModel) =>
    createModel.mutate(
      { ...v, provider_id: v.provider_id, weight: Number(v.weight ?? 1) },
      {
        onSuccess: () => {
          notify.success("模型已入库");
          mForm.resetFields();
        },
        onError: notify.error,
      },
    );

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      {catalog.isError && (
        <QueryErrorAlert
          title="LLM 渠道目录加载失败"
          error={catalog.error}
          retrying={catalog.isFetching}
          onRetry={() => void catalog.refetch()}
        />
      )}
      <Card title="提供商（base_url + 凭据，密文入库）">
        <Form<NewProvider> form={pForm} layout="inline" onFinish={addProvider} style={{ rowGap: 8 }}>
          <Form.Item name="name" rules={[{ required: true }]}>
            <Input placeholder="ark|siliconflow|qwen|deepseek" style={{ width: 180 }} />
          </Form.Item>
          <Form.Item name="base_url" rules={[{ required: true }, { type: "url", message: "需为合法 URL" }]}>
            <Input placeholder="https://.../v3" style={{ width: 320 }} />
          </Form.Item>
          <Form.Item name="api_key" rules={[{ required: true }]}>
            <Input.Password placeholder="API Key" style={{ width: 220 }} />
          </Form.Item>
          <Form.Item>
            <Button type="primary" htmlType="submit" loading={createProvider.isPending}>
              添加
            </Button>
          </Form.Item>
        </Form>
        <Table<LlmProvider>
          rowKey="id"
          size="small"
          pagination={{ pageSize: 10, showSizeChanger: false }}
          style={{ marginTop: 12 }}
          loading={catalog.isPending}
          dataSource={providers}
          columns={[
            { title: "ID", dataIndex: "id", width: 120, ellipsis: true },
            { title: "名称", dataIndex: "name", width: 120 },
            { title: "Base URL", dataIndex: "base_url" },
            { title: "Key", dataIndex: "api_key", width: 140 },
            {
              title: "操作",
              width: 90,
              render: (_, p) => (
                <Button
                  size="small"
                  loading={toggleProvider.isPending && toggleProvider.variables?.id === p.id}
                  onClick={() => toggleProvider.mutate(p, { onError: notify.error })}
                >
                  {p.enabled ? "停用" : "启用"}
                </Button>
              ),
            },
          ]}
        />
      </Card>
      <Card title="模型（轮询渠道 = 提供商 × 模型，weight 为轮询权重）">
        <Form<NewModel>
          form={mForm}
          layout="inline"
          onFinish={addModel}
          style={{ rowGap: 8 }}
          initialValues={{ model_type: "chat", weight: 1 }}
        >
          <Form.Item name="provider_id" rules={[{ required: true }]}>
            <Select
              style={{ width: 180 }}
              placeholder="提供商"
              options={providers.map((p) => ({ value: p.id, label: p.name }))}
            />
          </Form.Item>
          <Form.Item name="model_id" rules={[{ required: true }]}>
            <Input placeholder="ark-code-latest" style={{ width: 200 }} />
          </Form.Item>
          <Form.Item name="model_name" rules={[{ required: true }]}>
            <Input placeholder="展示名" style={{ width: 160 }} />
          </Form.Item>
          <Form.Item name="model_type">
            <Select style={{ width: 110 }} options={["chat", "embedding", "image"].map((v) => ({ value: v }))} />
          </Form.Item>
          <Form.Item name="weight">
            <InputNumber min={1} max={100} />
          </Form.Item>
          <Form.Item>
            <Button type="primary" htmlType="submit" loading={createModel.isPending}>
              添加
            </Button>
          </Form.Item>
        </Form>
        <Table<LlmModel>
          rowKey="id"
          size="small"
          pagination={{ pageSize: 10, showSizeChanger: false }}
          style={{ marginTop: 12 }}
          loading={catalog.isPending}
          dataSource={models}
          columns={[
            { title: "ID", dataIndex: "id", width: 120, ellipsis: true },
            {
              title: "提供商",
              dataIndex: "provider_id",
              width: 140,
              ellipsis: true,
              render: (id: string) => providers.find((p) => p.id === id)?.name ?? id,
            },
            { title: "模型 ID", dataIndex: "model_id" },
            { title: "展示名", dataIndex: "model_name", width: 160 },
            { title: "类型", dataIndex: "model_type", width: 90 },
            { title: "权重", dataIndex: "weight", width: 70 },
            {
              title: "操作",
              width: 90,
              render: (_, m) => (
                <Button
                  size="small"
                  loading={toggleModel.isPending && toggleModel.variables?.id === m.id}
                  onClick={() => toggleModel.mutate(m, { onError: notify.error })}
                >
                  {m.enabled ? "停用" : "启用"}
                </Button>
              ),
            },
          ]}
        />
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          渠道启停/换 Key 后由 ai-query 30s TTL 自动生效；坏凭据(401/403)自动冷却 300s，连续失败 5 次冷却 60s
          起指数退避。
        </Typography.Text>
      </Card>
    </Space>
  );
}

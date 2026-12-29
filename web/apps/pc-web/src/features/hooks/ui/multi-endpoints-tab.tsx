import type { WebhookEndpoint } from "@hq/shared";
import { Button, Card, Empty, Popconfirm, Space, Table, Tag, Typography } from "antd";
import { summarizeEndpointHealth } from "../lib/forms";
import { useEndpointsTab } from "../model/use-endpoints-tab";
import { EndpointFormModal } from "./endpoint-form-modal";
import { HOOK_CHANNEL_LABELS } from "./radar-logs-drawer";

/** 多端点 Hook 与自定义模板管理标签页。 */
export function MultiEndpointsTab() {
  const ctrl = useEndpointsTab();

  return (
    <>
      <Card
        title="多端点 Hook 与自定义模板（Webhook / 飞书 / 钉钉 / 企业微信）"
        extra={
          <Button type="primary" size="small" onClick={ctrl.openCreate}>
            + 新增端点
          </Button>
        }
      >
        <Table<WebhookEndpoint>
          rowKey="id"
          size="small"
          loading={ctrl.list.isLoading}
          dataSource={ctrl.list.data ?? []}
          locale={{
            emptyText: <Empty description="暂无自定义端点，点击右上角新增（支持飞书/钉钉/企微/HTTPS Webhook）" />,
          }}
          columns={[
            {
              title: "名称",
              dataIndex: "name",
              render: (v: string, r) => (
                <Space size={6} wrap>
                  <Typography.Text strong>{v}</Typography.Text>
                  <Tag color="blue">{HOOK_CHANNEL_LABELS[r.endpointType] ?? r.endpointType}</Tag>
                  {r.tradingHoursOnly && <Tag color="orange">仅交易时段</Tag>}
                  {!r.enabled && <Tag>已停用</Tag>}
                </Space>
              ),
            },
            { title: "目标地址", dataIndex: "url", ellipsis: true },
            {
              title: "模板",
              dataIndex: "templateBody",
              width: 110,
              render: (v: string) =>
                v ? <Tag color="purple">自定义模板</Tag> : <Typography.Text type="secondary">默认</Typography.Text>,
            },
            {
              title: "健康度",
              width: 185,
              render: (_, ep) => {
                const health = summarizeEndpointHealth(ep);
                return (
                  <Space size={4} wrap>
                    <Tag color={health.color}>{health.label}</Tag>
                    <Typography.Text
                      type={health.status === "degraded" ? "danger" : "secondary"}
                      style={{ fontSize: 12 }}
                    >
                      {health.failuresLabel}
                    </Typography.Text>
                    {health.status === "degraded" && health.lastErrorAt && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        最近失败 {new Date(health.lastErrorAt).toLocaleString()}
                      </Typography.Text>
                    )}
                  </Space>
                );
              },
            },
            {
              title: "操作",
              width: 245,
              render: (_, ep) => {
                const degraded = ep.healthStatus === "degraded";
                return (
                  <Space size={4}>
                    <Button
                      size="small"
                      type="primary"
                      ghost
                      loading={ctrl.testingId === ep.id}
                      onClick={() => ctrl.onTestEndpoint(ep)}
                    >
                      {degraded ? "测试恢复" : "测试"}
                    </Button>
                    <Button size="small" onClick={() => ctrl.openEdit(ep)}>
                      编辑
                    </Button>
                    <Popconfirm title="删除该端点？" onConfirm={() => ctrl.onDeleteEndpoint(ep.id)}>
                      <Button size="small" danger>
                        删除
                      </Button>
                    </Popconfirm>
                  </Space>
                );
              },
            },
          ]}
        />
      </Card>

      <EndpointFormModal
        form={ctrl.form}
        editing={ctrl.editing}
        open={ctrl.modalOpen}
        confirmLoading={ctrl.submitting}
        onCancel={() => ctrl.setModalOpen(false)}
        onFinish={ctrl.onFinish}
      />
    </>
  );
}

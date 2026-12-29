import {
  CHANNEL_OPTIONS,
  describeCondition,
  describeScreenFilters,
  MARKETS,
  marketLabel,
  parseScreenFilters,
  type StrategyRadar,
} from "@hq/shared";
import {
  Alert,
  Button,
  Card,
  Empty,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
} from "antd";
import { parseEndpointIdsJson, type RadarEditFormValues } from "../lib/forms";
import { useRadarsTab } from "../model/use-radars-tab";
import { HOOK_CHANNEL_LABELS, RadarLogsDrawer } from "./radar-logs-drawer";

const MARKET_OPTIONS = MARKETS.map((value) => ({ value, label: marketLabel(value) }));

function renderFilterTags(filtersJson?: string | null) {
  const tags = describeScreenFilters(parseScreenFilters(filtersJson)).map((item) => item.label);
  return tags.length > 0 ? (
    <Space size={4} wrap style={{ marginTop: 4 }}>
      {tags.map((t) => (
        <Tag key={t} style={{ marginInlineEnd: 0 }}>
          {t}
        </Tag>
      ))}
    </Space>
  ) : null;
}

/** 策略雷达标签页：展示雷达列表、编辑弹窗与投递日志抽屉。 */
export function RadarsTab() {
  const ctrl = useRadarsTab();

  return (
    <>
      <Card
        title="策略雷达（动态选股池 Hook）"
        extra={
          <Button size="small" onClick={() => void ctrl.radars.refetch()} loading={ctrl.radars.isFetching}>
            刷新
          </Button>
        }
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 12 }}
          title="在「AI 选股」工作台完成选股后，点击「保存为策略雷达」即可绑定一个或多个 Hook 端点，标的首次入池自动推送并记录投递状态。"
        />
        <Table<StrategyRadar>
          rowKey="id"
          size="small"
          loading={ctrl.radars.isLoading}
          dataSource={ctrl.radars.data ?? []}
          locale={{ emptyText: <Empty description="暂无策略雷达，去「AI 选股」保存一条吧" /> }}
          columns={[
            {
              title: "雷达名称",
              dataIndex: "name",
              render: (v: string, r) => (
                <div>
                  <Typography.Text strong>{v}</Typography.Text>
                  <div>
                    <Tag>{marketLabel(r.market)}</Tag>
                    <Tag color="geekblue">{HOOK_CHANNEL_LABELS[r.channelPrefer] ?? r.channelPrefer}</Tag>
                    <Tag>每 {r.intervalSec}s</Tag>
                    {r.tradingHoursOnly === 1 && <Tag color="orange">仅交易时段</Tag>}
                  </div>
                  {parseEndpointIdsJson(r.endpointIdsJson).length > 0 && (
                    <div style={{ marginTop: 4 }}>
                      <Space size={4} wrap>
                        {parseEndpointIdsJson(r.endpointIdsJson).map((id) => (
                          <Tag key={id} color="geekblue">
                            端点：{ctrl.endpointNames.get(id) ?? id}
                          </Tag>
                        ))}
                      </Space>
                    </div>
                  )}
                </div>
              ),
            },
            {
              title: "选股条件与过滤",
              dataIndex: "conditionJson",
              render: (v: string, r) => (
                <div>
                  <Typography.Text>{describeCondition(v)}</Typography.Text>
                  {renderFilterTags(r.filtersJson)}
                </div>
              ),
            },
            {
              title: "上次扫描",
              width: 150,
              render: (_, r) => (
                <div>
                  <div>命中 {r.lastHitCount} 只</div>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {r.lastRunAt ? new Date(r.lastRunAt).toLocaleString() : "尚未扫描"}
                  </Typography.Text>
                </div>
              ),
            },
            {
              title: "启用",
              width: 72,
              render: (_, r) => (
                <Switch size="small" checked={r.status === 1} onChange={(on) => ctrl.onToggle(r.id, on)} />
              ),
            },
            {
              title: "操作",
              width: 270,
              render: (_, r) => (
                <Space size={4}>
                  <Button
                    size="small"
                    type="primary"
                    ghost
                    loading={ctrl.runningRadarId === r.id}
                    onClick={() => ctrl.onRunNow(r)}
                  >
                    立即试跑
                  </Button>
                  <Button size="small" onClick={() => ctrl.setLogRadar(r)}>
                    日志
                  </Button>
                  <Button size="small" onClick={() => ctrl.openEdit(r)}>
                    编辑
                  </Button>
                  <Popconfirm title="删除该策略雷达？" onConfirm={() => ctrl.onDelete(r.id)}>
                    <Button size="small" danger>
                      删除
                    </Button>
                  </Popconfirm>
                </Space>
              ),
            },
          ]}
        />
      </Card>

      <RadarLogsDrawer radar={ctrl.logRadar} onClose={() => ctrl.setLogRadar(null)} />

      <Modal
        title={ctrl.editRadar ? `编辑雷达 · ${ctrl.editRadar.name}` : "编辑雷达"}
        open={ctrl.editRadar !== null}
        onCancel={() => ctrl.setEditRadar(null)}
        onOk={() => ctrl.editForm.submit()}
        confirmLoading={ctrl.updating}
        width={520}
      >
        <Form<RadarEditFormValues> form={ctrl.editForm} layout="vertical" onFinish={ctrl.onEditSubmit}>
          <Form.Item
            name="name"
            label="雷达名称"
            rules={[{ required: true, whitespace: true, message: "请输入雷达名称" }]}
          >
            <Input maxLength={64} placeholder="如：放量突破策略" />
          </Form.Item>
          <Form.Item name="market" label="市场" rules={[{ required: true }]}>
            <Select options={MARKET_OPTIONS} />
          </Form.Item>
          <Form.Item name="intervalSec" label="扫描间隔(秒)">
            <InputNumber min={30} max={3600} style={{ width: 160 }} />
          </Form.Item>
          <Form.Item name="channelPrefer" label="默认推送通道">
            <Select options={[...CHANNEL_OPTIONS]} />
          </Form.Item>
          <Form.Item name="endpointIds" label="绑定多端点（可选）">
            <Select
              mode="multiple"
              allowClear
              placeholder="选择绑定的 Hook 端点"
              options={ctrl.endpointOptions}
              loading={ctrl.endpoints.isLoading}
              optionFilterProp="label"
            />
          </Form.Item>
          <Form.Item name="cooldownSec" label="入池冷却(秒)">
            <InputNumber min={30} max={86400} style={{ width: 160 }} />
          </Form.Item>
          <Form.Item name="tradingHoursOnly" label="仅交易时段推送" valuePropName="checked">
            <Switch />
          </Form.Item>
        </Form>
      </Modal>
    </>
  );
}

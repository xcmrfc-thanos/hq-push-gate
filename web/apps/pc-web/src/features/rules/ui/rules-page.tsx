import { type AlertRule, marketLabel, type WebhookEndpoint } from "@hq/shared";
import { Button, Card, Empty, Popconfirm, Space, Switch, Table, Tag, Typography } from "antd";
import { describeRuleCondition, formatRuleTypeLabel, parseRuleEndpointIds } from "../lib/rule-condition";
import { useRulesController } from "../model/use-rules-controller";
import { DryRunModal } from "./dry-run-modal";
import { RuleForm } from "./rule-form";

function renderEndpointLabels(ids: string[], endpoints: WebhookEndpoint[] | undefined) {
  if (ids.length === 0) return <Typography.Text type="secondary">默认渠道</Typography.Text>;
  const byId = new Map((endpoints ?? []).map((ep) => [ep.id, ep]));
  return (
    <Space size={4} wrap>
      {ids.map((id) => (
        <Tag key={id} color="geekblue">
          {byId.get(id)?.name ?? id}
        </Tag>
      ))}
    </Space>
  );
}

/** 预警规则工作台：声明式视图，状态与副作用收口在 useRulesController。 */
export function RulesPage() {
  const ctrl = useRulesController();

  return (
    <Card
      title={ctrl.editing ? `编辑预警规则${ctrl.editing.symbol ? ` · ${ctrl.editing.symbol}` : ""}` : "预警规则"}
      extra={
        ctrl.editing && (
          <Button size="small" onClick={ctrl.resetForm}>
            取消编辑
          </Button>
        )
      }
    >
      <RuleForm
        form={ctrl.form}
        kind={ctrl.kind}
        editing={ctrl.editing !== null}
        saving={ctrl.saving}
        symbolOptions={ctrl.symbolOptions}
        symbolSearching={ctrl.symbolSearching}
        onSymbolKeywordChange={ctrl.setSymbolKeyword}
        endpointOptions={ctrl.endpointOptions}
        endpointsLoading={ctrl.endpoints.isLoading}
        onFinish={ctrl.onSubmit}
      />

      <Space style={{ marginBottom: 8 }} wrap>
        <Button
          disabled={ctrl.selectedRowKeys.length === 0}
          loading={ctrl.batchPending}
          onClick={() => ctrl.toggleBatch(1)}
        >
          批量启用
        </Button>
        <Button
          disabled={ctrl.selectedRowKeys.length === 0}
          loading={ctrl.batchPending}
          onClick={() => ctrl.toggleBatch(0)}
        >
          批量暂停
        </Button>
        <Typography.Text type="secondary">已选 {ctrl.selectedRowKeys.length} 条</Typography.Text>
      </Space>

      <Table<AlertRule>
        rowKey="id"
        rowSelection={{
          selectedRowKeys: ctrl.selectedRowKeys,
          onChange: (keys) => ctrl.setSelectedRowKeys(keys.map((k) => String(k))),
        }}
        size="middle"
        loading={ctrl.rules.isPending}
        pagination={{
          pageSize: 8,
          showSizeChanger: true,
          pageSizeOptions: [8, 16, 32],
          showTotal: (total) => `共 ${total} 条规则`,
        }}
        locale={{
          emptyText: ctrl.rules.isError ? (
            <Empty description="规则加载失败">
              <Button onClick={() => void ctrl.rules.refetch()}>重试</Button>
            </Empty>
          ) : (
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有规则，用上方表单创建第一条预警" />
          ),
        }}
        dataSource={ctrl.rules.data ?? []}
        columns={[
          { title: "市场", dataIndex: "market", render: (m: string) => marketLabel(m) },
          { title: "代码", dataIndex: "symbol" },
          { title: "类型", dataIndex: "ruleType", render: (_: string, r) => formatRuleTypeLabel(r) },
          {
            title: "条件",
            dataIndex: "condition",
            ellipsis: true,
            render: (_: string, r) => describeRuleCondition(r),
          },
          {
            title: "绑定端点",
            dataIndex: "endpointIds",
            width: 180,
            render: (_: unknown, r) => renderEndpointLabels(parseRuleEndpointIds(r), ctrl.endpoints.data),
          },
          { title: "冷却(秒)", dataIndex: "cooldownSec" },
          { title: "版本", dataIndex: "version" },
          {
            title: "启用",
            dataIndex: "status",
            render: (s: number, r) => (
              <Switch
                checked={s === 1}
                loading={ctrl.statusPendingId === r.id}
                onChange={(enabled) => r.id != null && ctrl.onToggleStatus(r.id, enabled)}
                aria-label="启用规则"
              />
            ),
          },
          {
            title: "操作",
            width: 320,
            render: (_, r) => (
              <Space size={4} wrap>
                <Button size="small" onClick={() => ctrl.startEdit(r)}>
                  编辑
                </Button>
                <Button size="small" onClick={() => ctrl.startClone(r)}>
                  克隆
                </Button>
                <Button
                  size="small"
                  loading={ctrl.dryRunPending && ctrl.dryRunTarget?.id === r.id}
                  onClick={() => ctrl.startDryRun(r)}
                >
                  试跑 Dry-Run
                </Button>
                <Popconfirm
                  title="删除该规则？"
                  okButtonProps={{ danger: true }}
                  onConfirm={() => (r.id != null ? ctrl.onDeleteRule(r.id) : undefined)}
                >
                  <Button danger size="small">
                    删除
                  </Button>
                </Popconfirm>
              </Space>
            ),
          },
        ]}
      />

      <DryRunModal target={ctrl.dryRunTarget} result={ctrl.dryRunResult} onClose={ctrl.closeDryRun} />
    </Card>
  );
}

import { Table, Tag } from "antd";
import type { ChannelRow } from "../api/channels";

export function ChannelTable({ rows, loading }: { rows: ChannelRow[]; loading: boolean }) {
  return (
    <Table<ChannelRow>
      rowKey="id"
      size="small"
      pagination={{ pageSize: 10, showSizeChanger: false }}
      loading={loading}
      dataSource={rows}
      columns={[
        { title: "ID", dataIndex: "id", width: 120, ellipsis: true },
        { title: "渠道", dataIndex: "channel", width: 80 },
        { title: "名称", dataIndex: "name", width: 120 },
        {
          title: "配置（服务端已脱敏）",
          dataIndex: "config",
          render: (c: Record<string, unknown>) => <code style={{ fontSize: 12 }}>{JSON.stringify(c ?? {})}</code>,
        },
        {
          title: "状态",
          dataIndex: "enabled",
          width: 80,
          render: (v: boolean) => (v ? <Tag color="green">启用</Tag> : <Tag>停用</Tag>),
        },
      ]}
    />
  );
}

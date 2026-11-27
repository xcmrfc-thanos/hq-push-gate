import { Card, Space, Table, Tag, Typography } from "antd";
import { useFewshotStats } from "@/features/fewshot";
import { ackRate, type DeliveryRuleStat, useDeliveryStats } from "../api/quality";

export function QualityTab() {
  const stats = useDeliveryStats();
  const fewshot = useFewshotStats();
  const fewCounts = fewshot.data ?? {};

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      <Card title="投递/ACK 统计（按规则聚合；数据源 alert_record，Doris alert_event_detail 按需启用后切换）">
        <Table<DeliveryRuleStat>
          rowKey={(r) => `${r.rule_id}:${r.market}:${r.symbol}`}
          size="small"
          pagination={{ pageSize: 20 }}
          loading={stats.isPending}
          dataSource={stats.data ?? []}
          columns={[
            { title: "规则ID", dataIndex: "rule_id", width: 80 },
            { title: "市场", dataIndex: "market", width: 90 },
            { title: "代码", dataIndex: "symbol", width: 110 },
            { title: "待投递", dataIndex: "pending", width: 80 },
            { title: "已投递", dataIndex: "sent", width: 80 },
            { title: "已ACK", dataIndex: "acked", width: 80 },
            { title: "已过期", dataIndex: "expired", width: 80 },
            {
              title: "ACK 率",
              width: 100,
              render: (_, r) => {
                const rate = ackRate(r);
                if (rate === null) return "—";
                return <Tag color={rate >= 30 ? "green" : rate > 0 ? "orange" : "red"}>{rate.toFixed(0)}%</Tag>;
              },
            },
          ]}
        />
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          判读口径（B28）：高投递 + 0 ACK = 噪声规则信号（建议收紧 direction/阈值）；ACK 率 ≥30% 绿 / 1~29% 橙 / 0% 红。
        </Typography.Text>
      </Card>
      <Card title="few-shot 语料统计（B27 飞轮；status:source = 条数）">
        <Space wrap>
          {Object.keys(fewCounts).length === 0 ? (
            <Typography.Text type="secondary">暂无数据（DB 未接入或表为空）</Typography.Text>
          ) : (
            Object.entries(fewCounts).map(([k, v]) => (
              <Tag key={k}>
                {k} = {v}
              </Tag>
            ))
          )}
        </Space>
      </Card>
    </Space>
  );
}

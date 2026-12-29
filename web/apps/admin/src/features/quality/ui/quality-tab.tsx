import { Card, Space, Table, Tag, Typography } from "antd";
import { useFewshotStats } from "@/features/fewshot";
import { QueryErrorAlert } from "@/shared/ui/query-error-alert";
import { ackRate, type DeliveryRuleStat, useDeliveryStats } from "../api/quality";

export function QualityTab() {
  const stats = useDeliveryStats();
  const fewshot = useFewshotStats();
  const fewCounts = fewshot.data ?? {};

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      <Card title="投递 / 确认统计（按规则聚合）">
        {stats.isError && (
          <QueryErrorAlert
            title="投递统计加载失败"
            error={stats.error}
            retrying={stats.isFetching}
            onRetry={() => void stats.refetch()}
          />
        )}
        <Table<DeliveryRuleStat>
          rowKey={(r) => `${r.rule_id}:${r.market}:${r.symbol}`}
          size="small"
          pagination={{ pageSize: 20 }}
          loading={stats.isPending}
          dataSource={stats.data ?? []}
          columns={[
            { title: "规则ID", dataIndex: "rule_id", width: 140, ellipsis: true },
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
          判读口径：高投递 + 0 确认表示规则噪声偏高（建议收紧方向或阈值）；ACK 率 ≥30% 绿 / 1~29% 橙 / 0% 红。
        </Typography.Text>
      </Card>
      <Card title="AI 示例语料统计（状态:来源 = 条数）">
        {fewshot.isError && (
          <QueryErrorAlert
            title="示例语料统计加载失败"
            error={fewshot.error}
            retrying={fewshot.isFetching}
            onRetry={() => void fewshot.refetch()}
          />
        )}
        <Space wrap>
          {Object.keys(fewCounts).length === 0 ? (
            <Typography.Text type="secondary">暂无数据</Typography.Text>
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

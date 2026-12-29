import { fmtVol, pctColor, type ScreenSummary } from "@hq/shared";
import { Card, Space, Statistic, Typography } from "antd";

/** 选股结果客观盘面汇总卡片（展示命中数、均涨幅、涨跌家数、热点摘要与免责声明）。 */
export function SummaryCard({ summary }: { summary: ScreenSummary }) {
  return (
    <Card size="small" title="盘面客观汇总">
      <Space size={28} wrap style={{ marginBottom: 10 }}>
        <Statistic title="命中标的" value={summary.total} suffix="只" />
        <Statistic
          title="平均涨跌幅"
          value={summary.avg_pct}
          precision={2}
          suffix="%"
          styles={{ content: { color: pctColor(summary.avg_pct) } }}
        />
        <Statistic title="涨 / 跌" value={`${summary.up_count} / ${summary.down_count}`} />
        {summary.total_amount > 0 && <Statistic title="累计成交额" value={`${fmtVol(summary.total_amount)}元`} />}
      </Space>
      <Space orientation="vertical" size={4} style={{ width: "100%" }}>
        {summary.highlights.map((h, idx) => (
          <Typography.Text key={`${idx}-${h}`} style={{ fontSize: 13 }}>
            • {h}
          </Typography.Text>
        ))}
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {summary.disclaimer}
        </Typography.Text>
      </Space>
    </Card>
  );
}

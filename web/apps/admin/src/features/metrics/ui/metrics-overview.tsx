import { errorMessage } from "@hq/web-core";
import { Alert, Button, Card, Col, Row, Statistic } from "antd";
import { useMetricsOverview } from "../api/metrics";

const ITEMS = [
  { key: "ticks_per_min", title: "近 60s Tick" },
  { key: "klines_24h", title: "24h K 线" },
  { key: "users", title: "用户总数" },
  { key: "rules_active", title: "启用规则数" },
] as const;

export function MetricsOverview() {
  const overview = useMetricsOverview();
  return (
    <Card
      size="small"
      title="系统指标概览"
      style={{ marginBottom: 16 }}
      loading={overview.isPending}
      extra={
        <Button size="small" loading={overview.isFetching} onClick={() => void overview.refetch()}>
          刷新
        </Button>
      }
    >
      {overview.isError ? (
        <Alert
          type="warning"
          showIcon
          title="系统指标暂不可用（接口未启用或后端升级中）"
          description={errorMessage(overview.error)}
        />
      ) : (
        <Row gutter={[24, 12]}>
          {ITEMS.map((item) => (
            <Col key={item.key} xs={12} md={6}>
              <Statistic title={item.title} value={overview.data?.[item.key] ?? "—"} />
            </Col>
          ))}
        </Row>
      )}
    </Card>
  );
}

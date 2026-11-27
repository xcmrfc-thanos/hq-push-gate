import type { AlertItem } from "@hq/web-core";
import { Badge, Button, Card, Empty, List, Space, Typography } from "antd";
import { useNavigate } from "react-router-dom";
import { realtime, useUnreadAlertCount } from "@/shared/api";

/**
 * 告警中心。送达 ACK 由实时层在收到时自动回执（docs/04 §7-2），本页的「已读」只是本地阅读状态，
 * 不再调用 ACK 接口（原实现把同一投递 ACK 三次，且服务端已 ACKED 时界面仍显示「待确认」）。
 */
export function AlertsPage() {
  const nav = useNavigate();
  const items = realtime.store((s) => s.alerts);
  const unread = useUnreadAlertCount();

  const open = (a: AlertItem) => {
    realtime.markRead([a.deliveryId]);
    nav(`/chart?symbol=${a.symbol}`);
  };

  return (
    <Card
      title={
        <Space>
          告警中心
          <Badge count={unread} />
        </Space>
      }
      extra={
        <Button size="small" disabled={unread === 0} onClick={() => realtime.markAllRead()}>
          全部标为已读
        </Button>
      }
      styles={{ body: { maxHeight: "70vh", overflow: "auto" } }}
    >
      <List<AlertItem>
        locale={{
          emptyText: (
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无告警" style={{ padding: 32 }}>
              <Button type="primary" onClick={() => nav("/rules")}>
                去配置预警规则
              </Button>
              <Typography.Paragraph type="secondary" style={{ marginTop: 12, fontSize: 12 }}>
                规则命中后实时推送；断线期间未送达的告警在 72h 窗口内自动补拉。
              </Typography.Paragraph>
            </Empty>
          ),
        }}
        dataSource={items}
        rowKey="deliveryId"
        renderItem={(a) => (
          <List.Item
            actions={[
              <Button key="view" size="small" type="link" onClick={() => open(a)}>
                看K线
              </Button>,
              a.read ? (
                <Typography.Text key="read" type="secondary">
                  已读
                </Typography.Text>
              ) : (
                <Button key="read" size="small" onClick={() => realtime.markRead([a.deliveryId])}>
                  标为已读
                </Button>
              ),
            ]}
          >
            <List.Item.Meta
              avatar={<Badge status={a.read ? "default" : "error"} />}
              title={
                <Typography.Text strong={!a.read}>
                  {a.symbol} · {a.title}
                </Typography.Text>
              }
              description={
                <>
                  {a.detail && <div>{a.detail}</div>}
                  <Typography.Text type="secondary">{new Date(a.ts).toLocaleString()}</Typography.Text>
                </>
              }
            />
          </List.Item>
        )}
      />
    </Card>
  );
}

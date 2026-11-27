import { Badge, Button, Empty, List } from "antd-mobile";
import { realtime, useUnreadAlertCount } from "@/shared/api";

/** H5 告警中心：送达 ACK 由实时层自动回执；此处「已读」只是本地阅读状态。 */
export function AlertsPage() {
  const items = realtime.store((s) => s.alerts);
  const unread = useUnreadAlertCount();

  return (
    <List
      header={
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
          <span>告警中心（72h 窗口内可补拉）{unread > 0 ? ` · ${unread} 条未读` : ""}</span>
          <Button
            size="mini"
            fill="none"
            color="primary"
            disabled={unread === 0}
            onClick={() => realtime.markAllRead()}
          >
            全部已读
          </Button>
        </div>
      }
    >
      {items.length === 0 && <Empty style={{ padding: 48 }} description="暂无告警" />}
      {items.map((a) => (
        <List.Item
          key={a.deliveryId}
          prefix={<Badge content={a.read ? null : Badge.dot} />}
          description={
            <>
              {a.detail && (
                <>
                  {a.detail}
                  <br />
                </>
              )}
              {new Date(a.ts).toLocaleString()}
            </>
          }
          onClick={a.read ? undefined : () => realtime.markRead([a.deliveryId])}
        >
          <span style={{ fontWeight: a.read ? 400 : 600 }}>
            {a.symbol} · {a.title}
          </span>
        </List.Item>
      ))}
    </List>
  );
}

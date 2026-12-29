import type { RadarTriggerLog, StrategyRadar } from "@hq/shared";
import { Button, Drawer, Empty, Space, Table, Tag, Typography } from "antd";
import { useNotify } from "@/shared/ui/notify";
import { useRadarLogs, useReplayRadarLog } from "../api/hooks";
import { parseRadarSymbols } from "../lib/forms";

export const HOOK_CHANNEL_LABELS: Readonly<Record<string, string>> = {
  webhook: "Webhook",
  feishu: "飞书机器人",
  dd: "钉钉机器人",
  wecom: "企业微信",
  email: "邮件",
  sms: "短信",
};

/** 策略雷达触发与投递日志抽屉，支持单条投递重放。 */
export function RadarLogsDrawer({ radar, onClose }: { radar: StrategyRadar | null; onClose: () => void }) {
  const notify = useNotify();
  const logs = useRadarLogs(radar?.id ?? null);
  const replay = useReplayRadarLog(radar?.id ?? "");

  return (
    <Drawer
      title={radar ? `投递日志 · ${radar.name}` : "投递日志"}
      open={radar !== null}
      onClose={onClose}
      size="large"
    >
      <Table<RadarTriggerLog>
        rowKey="id"
        size="small"
        loading={logs.isLoading}
        dataSource={logs.data ?? []}
        pagination={{ pageSize: 10 }}
        locale={{ emptyText: <Empty description="暂无触发与投递记录" /> }}
        columns={[
          {
            title: "触发时间",
            dataIndex: "triggeredAt",
            width: 165,
            render: (v: string) => new Date(v).toLocaleString(),
          },
          {
            title: "事件",
            dataIndex: "eventType",
            width: 105,
            render: (v: string) => <Tag color="blue">{v}</Tag>,
          },
          { title: "入池", dataIndex: "hitCount", width: 60 },
          {
            title: "命中标的",
            dataIndex: "symbolsJson",
            width: 260,
            render: (v: string, row) => {
              const symbols = parseRadarSymbols(v);
              if (symbols.length === 0) return <Typography.Text type="secondary">—</Typography.Text>;
              return (
                <Space size={4} wrap>
                  {symbols.map((s, i) => (
                    <Tag key={`${row.id}-${s.symbol}-${i}`} color="geekblue">
                      {s.name ? `${s.symbol} ${s.name}` : s.symbol}
                      {s.pct != null ? ` ${s.pct > 0 ? "+" : ""}${s.pct.toFixed(2)}%` : ""}
                    </Tag>
                  ))}
                </Space>
              );
            },
          },
          {
            title: "通道 / 端点",
            width: 130,
            render: (_, row) => (
              <span>
                {row.endpointName
                  ? `${row.endpointName} (${row.channel})`
                  : (HOOK_CHANNEL_LABELS[row.channel] ?? row.channel)}
              </span>
            ),
          },
          {
            title: "投递结果",
            render: (_, row) => (
              <Space size={4} wrap>
                <Tag color={row.delivered === 1 ? "success" : "error"}>{row.delivered === 1 ? "成功" : "失败"}</Tag>
                {row.statusCode != null && <Tag>HTTP {row.statusCode}</Tag>}
                {row.latencyMs != null && <Typography.Text type="secondary">{row.latencyMs}ms</Typography.Text>}
                {row.errorMsg && (
                  <Typography.Text type="danger" style={{ fontSize: 12 }}>
                    {row.errorMsg}
                  </Typography.Text>
                )}
              </Space>
            ),
          },
          {
            title: "操作",
            width: 85,
            render: (_, row) => (
              <Button
                size="small"
                loading={replay.isPending && replay.variables === row.id}
                onClick={() =>
                  replay.mutate(row.id, {
                    onSuccess: (r) =>
                      r.delivered
                        ? notify.success(`重放成功（HTTP ${r.statusCode ?? 200}，${r.latencyMs ?? 0}ms）`)
                        : notify.warning(`重放失败：${r.errorMsg ?? "请检查端点"}`),
                    onError: (e) => notify.error(e),
                  })
                }
              >
                重放
              </Button>
            ),
          },
        ]}
      />
    </Drawer>
  );
}

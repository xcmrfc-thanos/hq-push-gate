import { Button, Card, Input, Select, Space, Table, Tag } from "antd";
import { useState } from "react";
import { useNotify } from "@/shared/ui/notify";
import { QueryErrorAlert } from "@/shared/ui/query-error-alert";
import {
  type FewshotSample,
  type FewshotStatus,
  useFewshotSamples,
  useFewshotStats,
  usePatchFewshot,
} from "../api/fewshot";

const STATUS_COLORS: Record<string, string> = { ACTIVE: "green", PENDING: "orange", REJECTED: "red" };
const STATUS_LABELS: Record<string, string> = { ACTIVE: "已启用", PENDING: "待审核", REJECTED: "已驳回" };

export function FewshotTab() {
  const notify = useNotify();
  const [statusFilter, setStatusFilter] = useState<FewshotStatus | undefined>(undefined);
  const samples = useFewshotSamples(statusFilter);
  const stats = useFewshotStats();
  const patch = usePatchFewshot();
  const [editing, setEditing] = useState<FewshotSample | null>(null);
  const [editText, setEditText] = useState("");

  const saveCondition = () => {
    if (!editing) return;
    patch.mutate(
      { id: editing.id, condition_json: editText },
      {
        onSuccess: () => {
          notify.success("条件已补录（校验通过，状态已置为待审核，确认后可启用）");
          setEditing(null);
        },
        onError: notify.error,
      },
    );
  };

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      {stats.isError && (
        <QueryErrorAlert
          title="示例语料统计加载失败"
          error={stats.error}
          retrying={stats.isFetching}
          onRetry={() => void stats.refetch()}
        />
      )}
      {samples.isError && (
        <QueryErrorAlert
          title="示例语料列表加载失败"
          error={samples.error}
          retrying={samples.isFetching}
          onRetry={() => void samples.refetch()}
        />
      )}
      <Space wrap>
        {Object.entries(stats.data ?? {}).map(([k, v]) => (
          <Tag key={k}>
            {k} = {v}
          </Tag>
        ))}
        <Select<FewshotStatus | undefined>
          allowClear
          placeholder="按状态过滤"
          aria-label="按状态过滤"
          style={{ width: 140 }}
          value={statusFilter}
          onChange={setStatusFilter}
          options={(["ACTIVE", "PENDING", "REJECTED"] as const).map((v) => ({
            value: v,
            label: STATUS_LABELS[v] ?? v,
          }))}
        />
      </Space>
      <Table<FewshotSample>
        rowKey="id"
        size="small"
        pagination={{ pageSize: 20 }}
        loading={samples.isPending}
        dataSource={samples.data ?? []}
        columns={[
          { title: "ID", dataIndex: "id", width: 120, ellipsis: true },
          { title: "问题", dataIndex: "question", ellipsis: true },
          {
            title: "条件",
            dataIndex: "condition_json",
            ellipsis: true,
            render: (c: string | null) => <code style={{ fontSize: 12 }}>{c ?? "—"}</code>,
          },
          { title: "来源", dataIndex: "source", width: 130 },
          {
            title: "状态",
            dataIndex: "status",
            width: 90,
            render: (s: string) => <Tag color={STATUS_COLORS[s] ?? "default"}>{STATUS_LABELS[s] ?? s}</Tag>,
          },
          { title: "次数", dataIndex: "hit_count", width: 70 },
          {
            title: "操作",
            width: 240,
            render: (_, r) => (
              <Space>
                <Button
                  size="small"
                  onClick={() => {
                    setEditing(r);
                    setEditText(r.condition_json ?? "");
                  }}
                >
                  补条件
                </Button>
                <Button
                  size="small"
                  type="primary"
                  ghost
                  disabled={r.status === "ACTIVE"}
                  onClick={() => patch.mutate({ id: r.id, status: "ACTIVE" }, { onError: notify.error })}
                >
                  启用
                </Button>
                <Button
                  size="small"
                  danger
                  disabled={r.status === "REJECTED"}
                  onClick={() => patch.mutate({ id: r.id, status: "REJECTED" }, { onError: notify.error })}
                >
                  驳回
                </Button>
              </Space>
            ),
          },
        ]}
      />
      {editing && (
        <Card title={`补录条件 #${editing.id}（规则条件校验）`}>
          <Input.TextArea
            rows={3}
            value={editText}
            onChange={(e) => setEditText(e.target.value)}
            placeholder='{"type":"PCT_CHANGE","threshold":5,"direction":"up"}'
          />
          <Space style={{ marginTop: 8 }}>
            <Button type="primary" loading={patch.isPending} onClick={saveCondition}>
              保存
            </Button>
            <Button onClick={() => setEditing(null)}>取消</Button>
          </Space>
        </Card>
      )}
    </Space>
  );
}

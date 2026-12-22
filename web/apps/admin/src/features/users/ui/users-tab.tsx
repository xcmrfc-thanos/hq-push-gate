import { Button, Card, Input, Popconfirm, Select, Space, Table, Tag, Typography } from "antd";
import { useState } from "react";
import { useNotify } from "@/shared/ui/notify";
import { type AdminUser, type AdminUsersQuery, useDisableUser, useEnableUser, useUsers } from "../api/users";

const PAGE_SIZE = 20;

function formatTime(v: string | number | null): string {
  if (v === null || v === "") return "—";
  const ms = typeof v === "number" ? (v < 1e12 ? v * 1000 : v) : Date.parse(v);
  if (!Number.isFinite(ms)) return String(v);
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** 审计结果提示：优先展示服务端返回的审计日志 ID（若有），否则给出留痕确认。 */
export function auditResultMessage(action: "禁用" | "启用", username: string, result: unknown): string {
  const r = typeof result === "object" && result !== null ? (result as Record<string, unknown>) : {};
  const auditId = r.audit_id ?? r.auditId ?? r.audit_log_id ?? r.auditLogId;
  const base =
    action === "禁用"
      ? `已禁用用户 ${username}（已吊销全部登录态并写入审计日志`
      : `已启用用户 ${username}（已写入审计日志`;
  return auditId ? `${base} #${String(auditId)}）` : `${base}）`;
}

export function UsersTab() {
  const notify = useNotify();
  const [keyword, setKeyword] = useState("");
  const [statusFilter, setStatusFilter] = useState<AdminUsersQuery["status"]>("");
  const [offset, setOffset] = useState(0);
  const [actingId, setActingId] = useState<string | null>(null);

  const query: AdminUsersQuery = { keyword, status: statusFilter, limit: PAGE_SIZE, offset };
  const users = useUsers(query);
  const disableUser = useDisableUser();
  const enableUser = useEnableUser();

  const page = users.data ?? { items: [], total: 0 };

  const runAction = (user: AdminUser, action: "disable" | "enable") => {
    const label = user.username || user.id;
    setActingId(user.id);
    const mutation = action === "disable" ? disableUser : enableUser;
    mutation.mutate(user.id, {
      onSuccess: (data) => notify.success(auditResultMessage(action === "disable" ? "禁用" : "启用", label, data)),
      onError: notify.error,
      onSettled: () => setActingId(null),
    });
  };

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      <Card title="用户治理（/api/v1/admin/users：关键词搜索 / 状态筛选 / 禁用与解禁留痕）">
        <Space wrap style={{ marginBottom: 16 }}>
          <Input.Search
            allowClear
            placeholder="搜索用户名 / 邮箱 / 手机号 / 用户 ID"
            style={{ width: 320 }}
            onSearch={(v) => {
              setKeyword(v.trim());
              setOffset(0);
            }}
          />
          <Select<AdminUsersQuery["status"]>
            value={statusFilter}
            style={{ width: 140 }}
            aria-label="状态筛选"
            options={[
              { value: "", label: "全部状态" },
              { value: "1", label: "正常" },
              { value: "0", label: "已禁用" },
            ]}
            onChange={(v) => {
              setStatusFilter(v);
              setOffset(0);
            }}
          />
          <Button onClick={() => void users.refetch()} loading={users.isFetching}>
            刷新
          </Button>
        </Space>
        <Table<AdminUser>
          rowKey={(r) => r.id || `${r.username}:${r.createdAt}`}
          size="small"
          loading={users.isPending}
          dataSource={page.items}
          scroll={{ x: 980 }}
          pagination={{
            current: Math.floor(offset / PAGE_SIZE) + 1,
            pageSize: PAGE_SIZE,
            total: page.total,
            showSizeChanger: false,
            showTotal: (t) => `共 ${t} 名用户`,
            onChange: (p) => setOffset((p - 1) * PAGE_SIZE),
          }}
          columns={[
            { title: "用户 ID", dataIndex: "id", width: 240, ellipsis: true },
            { title: "用户名", dataIndex: "username", width: 160, ellipsis: true },
            {
              title: "邮箱 / 手机",
              width: 220,
              render: (_, r) => r.email || r.phone || "—",
              ellipsis: true,
            },
            {
              title: "角色",
              dataIndex: "role",
              width: 90,
              render: (v: string) => <Tag color={v === "ADMIN" ? "purple" : "default"}>{v}</Tag>,
            },
            {
              title: "套餐",
              dataIndex: "planType",
              width: 80,
              render: (v: string) => v || "—",
            },
            {
              title: "状态",
              dataIndex: "status",
              width: 90,
              render: (v: 0 | 1) => (v === 1 ? <Tag color="green">正常</Tag> : <Tag color="red">已禁用</Tag>),
            },
            {
              title: "创建时间",
              dataIndex: "createdAt",
              width: 150,
              render: (v: string | number | null) => formatTime(v),
            },
            {
              title: "操作",
              width: 110,
              fixed: "right",
              render: (_, r) => {
                const label = r.username || r.id;
                const loading = actingId === r.id;
                return r.status === 1 ? (
                  <Popconfirm
                    title="确认禁用该用户？"
                    description={`禁用 ${label} 后将立即吊销其全部登录态，不可再登录，并写入管理审计日志。`}
                    okText="确认禁用"
                    cancelText="取消"
                    okButtonProps={{ danger: true }}
                    onConfirm={() => runAction(r, "disable")}
                  >
                    <Button danger size="small" loading={loading}>
                      禁用
                    </Button>
                  </Popconfirm>
                ) : (
                  <Popconfirm
                    title="确认启用该用户？"
                    description={`启用 ${label} 后该用户可重新登录，并写入管理审计日志。`}
                    okText="确认启用"
                    cancelText="取消"
                    onConfirm={() => runAction(r, "enable")}
                  >
                    <Button type="primary" size="small" loading={loading}>
                      启用
                    </Button>
                  </Popconfirm>
                );
              },
            },
          ]}
        />
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          禁用 = status 置 0 + 吊销全部令牌（auth:disabled）+ 审计留痕；启用 = status 置 1 + 清理禁用标记 +
          审计留痕。命中筛选无结果时请调整关键词或状态。
        </Typography.Text>
      </Card>
    </Space>
  );
}

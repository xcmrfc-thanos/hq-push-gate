import type { PlanView } from "@hq/api-client";
import { queryKeys } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Alert, Button, Card, Descriptions, Form, Input, Modal, Space, Typography } from "antd";
import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { api, queryClient, session } from "@/shared/api";
import { useNotify } from "@/shared/ui/notify";

/** 到期时间兼容秒/毫秒时间戳与 ISO 字符串；空值视为未设置。 */
export function formatExpireTime(value: PlanView["expireTime"]): string {
  if (value === null || value === undefined || value === "") return "未设置";
  if (typeof value === "number") {
    const d = new Date(value < 1e12 ? value * 1000 : value);
    return Number.isNaN(d.getTime()) ? String(value) : d.toLocaleString();
  }
  const asNumber = Number(value);
  if (Number.isFinite(asNumber)) {
    const d = new Date(asNumber < 1e12 ? asNumber * 1000 : asNumber);
    return Number.isNaN(d.getTime()) ? String(value) : d.toLocaleString();
  }
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? String(value) : d.toLocaleString();
}

function downloadJson(filename: string, data: unknown): void {
  const json = JSON.stringify(data, null, 2);
  const blob = new Blob([json], { type: "application/json" });
  const href =
    typeof URL.createObjectURL === "function"
      ? URL.createObjectURL(blob)
      : `data:application/json;charset=utf-8,${encodeURIComponent(json)}`;
  const anchor = document.createElement("a");
  anchor.href = href;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  if (typeof URL.revokeObjectURL === "function" && href.startsWith("blob:")) URL.revokeObjectURL(href);
}

/** 个人中心：套餐配额/到期、邮箱与手机绑定、个人数据导出与注销账号。 */
export function AccountPage() {
  const nav = useNavigate();
  const notify = useNotify();
  const userId = session((s) => s.userId);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [password, setPassword] = useState("");

  const plan = useQuery({
    queryKey: queryKeys.mePlan(),
    queryFn: ({ signal }) => api.getPlan({ signal }),
    retry: false,
  });

  const bindEmail = useMutation({
    mutationFn: (email: string) => api.bindEmail(email),
    onSuccess: () => notify.success("邮箱已绑定"),
    onError: (e) => notify.error(e),
  });

  const bindPhone = useMutation({
    mutationFn: (phone: string) => api.bindPhone(phone),
    onSuccess: () => notify.success("手机号已绑定"),
    onError: (e) => notify.error(e),
  });

  const exportData = useMutation({
    mutationFn: () => api.exportMyData(),
    onSuccess: (data) => {
      downloadJson(`hq-my-data-${userId ?? "me"}.json`, data);
      notify.success("个人数据已导出");
    },
    onError: (e) => notify.error(e),
  });

  const deleteAccount = useMutation({
    mutationFn: (pwd: string) => api.deleteAccount(pwd),
    onSuccess: () => {
      setDeleteOpen(false);
      session.getState().clear();
      queryClient.clear();
      notify.success("账号已注销");
      nav("/login", { replace: true });
    },
    onError: (e) => notify.error(e),
  });

  const confirmDelete = () => {
    if (!password.trim()) {
      notify.warning("请输入当前密码以确认注销");
      return;
    }
    deleteAccount.mutate(password);
  };

  const view = plan.data;

  return (
    <Space orientation="vertical" size="middle" style={{ width: "100%" }}>
      <Typography.Title level={3} style={{ margin: 0 }}>
        个人中心
      </Typography.Title>

      <Card title="当前套餐与配额" loading={plan.isLoading}>
        {plan.isError && <Alert type="error" showIcon message="套餐信息加载失败" style={{ marginBottom: 16 }} />}
        <Descriptions size="small" column={2} bordered>
          <Descriptions.Item label="套餐类型">{view?.planType || "free"}</Descriptions.Item>
          <Descriptions.Item label="到期时间">{formatExpireTime(view?.expireTime)}</Descriptions.Item>
          <Descriptions.Item label="H5 订阅配额">{view?.h5MaxSub ?? "-"}</Descriptions.Item>
          <Descriptions.Item label="API 订阅配额">{view?.apiMaxSub ?? "-"}</Descriptions.Item>
          <Descriptions.Item label="允许短信通知">{view?.allowSms ? "是" : "否"}</Descriptions.Item>
          <Descriptions.Item label="默认推送通道">{view?.channelDefault || "-"}</Descriptions.Item>
        </Descriptions>
      </Card>

      <Card title="绑定邮箱">
        <Form layout="inline" onFinish={(v: { email: string }) => bindEmail.mutate(v.email)}>
          <Form.Item
            name="email"
            rules={[
              { required: true, message: "请输入邮箱" },
              { type: "email", message: "邮箱格式不正确" },
            ]}
          >
            <Input placeholder="you@example.com" autoComplete="email" style={{ width: 260 }} />
          </Form.Item>
          <Button type="primary" htmlType="submit" loading={bindEmail.isPending}>
            绑定 / 更新邮箱
          </Button>
        </Form>
      </Card>

      <Card title="绑定手机号">
        <Form layout="inline" onFinish={(v: { phone: string }) => bindPhone.mutate(v.phone)}>
          <Form.Item
            name="phone"
            rules={[
              { required: true, message: "请输入手机号" },
              { pattern: /^1\d{10}$/, message: "请输入 11 位手机号" },
            ]}
          >
            <Input placeholder="13800138000" autoComplete="tel" style={{ width: 260 }} />
          </Form.Item>
          <Button type="primary" htmlType="submit" loading={bindPhone.isPending}>
            绑定 / 更新手机号
          </Button>
        </Form>
      </Card>

      <Card title="个人数据导出（GDPR）">
        <Space orientation="vertical">
          <Typography.Text type="secondary">导出当前账号的全部个人数据（JSON 文件下载）。</Typography.Text>
          <Button onClick={() => exportData.mutate()} loading={exportData.isPending}>
            导出我的数据
          </Button>
        </Space>
      </Card>

      <Card title="注销账号">
        <Space orientation="vertical">
          <Typography.Text type="danger">注销后账号及关联数据将被永久删除，且无法恢复。</Typography.Text>
          <Button danger onClick={() => setDeleteOpen(true)}>
            注销账号
          </Button>
        </Space>
      </Card>

      <Modal
        title="确认注销账号"
        open={deleteOpen}
        okText="确认注销"
        okButtonProps={{ danger: true }}
        confirmLoading={deleteAccount.isPending}
        onOk={confirmDelete}
        onCancel={() => setDeleteOpen(false)}
      >
        <Space orientation="vertical" style={{ width: "100%" }}>
          <Typography.Paragraph>此操作不可撤销。请输入当前密码进行二次确认：</Typography.Paragraph>
          <Input.Password
            placeholder="当前密码"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            autoComplete="current-password"
          />
        </Space>
      </Modal>
    </Space>
  );
}

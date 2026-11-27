import type { AuthSession } from "@hq/api-client";
import { useMutation } from "@tanstack/react-query";
import { Button, Card, Form, Input, Tabs } from "antd-mobile";
import { useLocation, useNavigate } from "react-router-dom";
import { api, session } from "@/shared/api";
import { toast } from "@/shared/ui/toast";

type Mode = "login" | "register";
interface Credentials {
  username: string;
  password: string;
}

const AUTH_ERRORS = { 40101: "用户名或密码错误" };

export function LoginPage() {
  const nav = useNavigate();
  const location = useLocation();
  const from = (location.state as { from?: string } | null)?.from ?? "/quotes";

  const auth = useMutation<AuthSession, Error, { mode: Mode; values: Credentials }>({
    mutationFn: ({ mode, values }) =>
      mode === "login" ? api.login(values.username, values.password) : api.register(values.username, values.password),
    onSuccess: (data) => {
      session.getState().setSession({
        userId: data.user_id,
        accessToken: data.access_token,
        refreshToken: data.refresh_token,
      });
      nav(from, { replace: true });
    },
    onError: (e) => toast.error(e, AUTH_ERRORS),
  });

  const form = (mode: Mode, text: string) => (
    <Card>
      <Form
        layout="vertical"
        onFinish={(values: Credentials) => auth.mutate({ mode, values })}
        footer={
          <Button block type="submit" color="primary" size="large" loading={auth.isPending}>
            {text}
          </Button>
        }
      >
        <Form.Item name="username" label="用户名" rules={[{ required: true, message: "请输入用户名" }]}>
          <Input placeholder="请输入用户名" autoComplete="username" />
        </Form.Item>
        <Form.Item name="password" label="密码" rules={[{ required: true, min: 6, message: "至少 6 位" }]}>
          <Input type="password" placeholder="至少 6 位" autoComplete="current-password" />
        </Form.Item>
      </Form>
    </Card>
  );

  return (
    <div className="login-backdrop">
      <h2 className="login-title">hq-push-gate</h2>
      <p className="login-subtitle">多市场行情 · 条件预警 · 实时推送</p>
      <Tabs>
        <Tabs.Tab title="登录" key="login">
          {form("login", "登录")}
        </Tabs.Tab>
        <Tabs.Tab title="注册" key="register">
          {form("register", "注册")}
        </Tabs.Tab>
      </Tabs>
    </div>
  );
}

import type { AuthSession } from "@hq/api-client";
import { getTurnstileSiteKey, TurnstileWidget } from "@hq/web-core";
import { useMutation } from "@tanstack/react-query";
import { Button, Card, Form, Input, Tabs } from "antd-mobile";
import { useState } from "react";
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
  const siteKey = getTurnstileSiteKey();
  const [captchaTokens, setCaptchaTokens] = useState<Record<Mode, string>>({ login: "", register: "" });
  const [captchaNonce, setCaptchaNonce] = useState<Record<Mode, number>>({ login: 0, register: 0 });

  const resetCaptcha = (mode: Mode) => {
    setCaptchaTokens((prev) => ({ ...prev, [mode]: "" }));
    setCaptchaNonce((prev) => ({ ...prev, [mode]: prev[mode] + 1 }));
  };

  const auth = useMutation<AuthSession, Error, { mode: Mode; values: Credentials }>({
    mutationFn: ({ mode, values }) => {
      const captchaToken = captchaTokens[mode].trim();
      return mode === "login"
        ? api.login(values.username, values.password, captchaToken || undefined)
        : api.register(values.username, values.password, captchaToken || undefined);
    },
    onSuccess: (data) => {
      session.getState().setSession({
        userId: data.user_id,
        accessToken: data.access_token,
        refreshToken: data.refresh_token,
      });
      nav(from, { replace: true });
    },
    onError: (e, variables) => {
      resetCaptcha(variables.mode);
      toast.error(e, AUTH_ERRORS);
    },
  });

  const form = (mode: Mode, text: string) => (
    <Card>
      <Form
        layout="vertical"
        onFinish={(values: Credentials) => {
          if (siteKey && !captchaTokens[mode].trim()) {
            toast.info("请先完成人机校验");
            return;
          }
          auth.mutate({ mode, values });
        }}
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
        {siteKey && (
          <Form.Item label="人机校验">
            <TurnstileWidget
              key={`${mode}-${captchaNonce[mode]}`}
              siteKey={siteKey}
              action={mode}
              theme="light"
              onToken={(token) => setCaptchaTokens((prev) => ({ ...prev, [mode]: token }))}
            />
          </Form.Item>
        )}
      </Form>
    </Card>
  );

  return (
    <div className="login-backdrop">
      <h2 className="login-title">智析平台</h2>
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

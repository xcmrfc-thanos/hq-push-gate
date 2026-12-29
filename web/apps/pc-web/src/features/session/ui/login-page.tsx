import type { AuthSession } from "@hq/api-client";
import { getTurnstileSiteKey, TurnstileWidget } from "@hq/web-core";
import { useMutation } from "@tanstack/react-query";
import { Button, Card, Form, Input, Tabs, Typography } from "antd";
import { useCallback, useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { api, session } from "@/shared/api";
import { useNotify } from "@/shared/ui/notify";

type Mode = "login" | "register";
interface Credentials {
  username: string;
  password: string;
}
interface SubmitPayload extends Credentials {
  captchaToken?: string;
}

/** 登录/注册失败的 40101 是「账号或密码错误」，不是会话过期。 */
const AUTH_ERRORS = { 40101: "用户名或密码错误" };

/** 登录与注册页：仅在失败时重置人机校验组件，保留已输入的账号与密码。 */
export function LoginPage() {
  const nav = useNavigate();
  const location = useLocation();
  const notify = useNotify();
  const from = (location.state as { from?: string } | null)?.from ?? "/market";
  const [captchaNonce, setCaptchaNonce] = useState(0);

  const auth = useMutation<AuthSession, Error, { mode: Mode; values: SubmitPayload }>({
    mutationFn: ({ mode, values }) => {
      const { username, password, captchaToken } = values;
      if (mode === "login") {
        return captchaToken ? api.login(username, password, captchaToken) : api.login(username, password);
      }
      return captchaToken ? api.register(username, password, captchaToken) : api.register(username, password);
    },
    onSuccess: (data) => {
      session.getState().setSession({
        userId: data.user_id,
        accessToken: data.access_token,
        refreshToken: data.refresh_token,
      });
      nav(from, { replace: true });
    },
    onError: (e) => {
      // 失败后仅重置人机校验令牌（token 一次性），不销毁表单输入
      setCaptchaNonce((n) => n + 1);
      notify.error(e, AUTH_ERRORS);
    },
  });

  const form = (mode: Mode) => (
    <AuthForm
      key={mode}
      captchaNonce={captchaNonce}
      submitting={auth.isPending}
      onFinish={(values) => auth.mutate({ mode, values })}
    />
  );

  return (
    <div className="login-backdrop">
      <Typography.Title level={2} style={{ color: "#fff", marginBottom: 4 }}>
        智析平台 · hq-push-gate
      </Typography.Title>
      <Typography.Paragraph style={{ color: "rgba(255,255,255,0.75)", marginBottom: 32 }}>
        多市场行情 · 条件预警 · 实时推送
      </Typography.Paragraph>
      <Card className="login-card" styles={{ body: { padding: 28 } }}>
        <Tabs
          centered
          items={[
            { key: "login", label: "登录", children: form("login") },
            { key: "register", label: "注册", children: form("register") },
          ]}
        />
      </Card>
      <Typography.Text style={{ color: "rgba(255,255,255,0.55)", marginTop: 24, fontSize: 12 }}>
        服务端保留窗口 72h 内告警可补拉
      </Typography.Text>
    </div>
  );
}

function AuthForm({
  captchaNonce,
  submitting,
  onFinish,
}: {
  captchaNonce: number;
  submitting: boolean;
  onFinish: (v: SubmitPayload) => void;
}) {
  const notify = useNotify();
  const siteKey = getTurnstileSiteKey();
  const [captchaToken, setCaptchaToken] = useState("");
  const handleCaptchaError = useCallback(() => setCaptchaToken(""), []);

  useEffect(() => {
    if (captchaNonce > 0) setCaptchaToken("");
  }, [captchaNonce]);

  const submit = (values: Credentials) => {
    if (siteKey && !captchaToken) {
      notify.warning("请先完成人机验证");
      return;
    }
    onFinish({ ...values, captchaToken: siteKey ? captchaToken : undefined });
  };

  return (
    <Form<Credentials> layout="vertical" onFinish={submit} requiredMark={false}>
      <Form.Item name="username" label="用户名" rules={[{ required: true, message: "请输入用户名" }]}>
        <Input placeholder="username" size="large" autoComplete="username" />
      </Form.Item>
      <Form.Item name="password" label="密码" rules={[{ required: true, min: 6, message: "至少 6 位" }]}>
        <Input.Password placeholder="至少 6 位" size="large" autoComplete="current-password" />
      </Form.Item>
      {siteKey && (
        <Form.Item>
          <TurnstileWidget
            key={captchaNonce}
            siteKey={siteKey}
            onToken={setCaptchaToken}
            onError={handleCaptchaError}
          />
        </Form.Item>
      )}
      <Button type="primary" htmlType="submit" block size="large" loading={submitting}>
        提交
      </Button>
    </Form>
  );
}

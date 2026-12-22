# 防滥用与风控配置（biz-service + 跨服务边界）

> 覆盖 docs/13 §四「防滥用与风控」：验证码、账号锁定、按账号/手机号限频、短信/邮件日限额、可信代理/XFF 口径。
> `biz-service` 负责登录/注册/绑定面；实际短信/邮件发送在 `notify`（runtime 范围），LLM 在 `ai-query`（runtime 范围）。

## 1. 验证码（登录 / 注册）

`biz-service` 提供可插拔 `CaptchaVerifier`：

| `HQ_CAPTCHA_PROVIDER` | 行为 | 允许 profile |
|---|---|---|
| `none`（默认） | `NoopCaptchaVerifier` 旁路 | 仅 dev/staging；**prod 启动失败** |
| `turnstile` | Cloudflare Turnstile 兼容 `siteverify` form 校验（secret, response, remoteip） | dev/prod（prod 必选） |

环境变量：

```bash
HQ_CAPTCHA_PROVIDER=turnstile
HQ_TURNSTILE_SECRET=<real-turnstile-secret>       # prod 缺失或 dev- 前缀启动失败
HQ_TURNSTILE_VERIFY_URL=https://challenges.cloudflare.com/turnstile/v0/siteverify
HQ_CAPTCHA_TIMEOUT_MS=3000
```

客户端请求（`POST /api/v1/auth/login`、`/api/v1/auth/register`）：

```json
{
  "username": "alice",
  "password": "......",
  "captcha_token": "<turnstile-token>"
}
```

- token 字段兼容：`captcha_token` / `captchaToken` / `turnstile_token` / `cf-turnstile-response`。
- 校验失败/缺失：HTTP 400 `code=40010`；验证服务不可达按 fail-closed 拒绝（`captcha verification unavailable`）。
- 前端接入：登录/注册表单渲染 Turnstile 组件并将 token 放入 `captcha_token`；仅本地开发使用 `HQ_CAPTCHA_PROVIDER=none`。

## 2. 账号锁定（登录失败）

Redis 计数 + TTL，多副本共享：

| 配置（Spring / env） | 默认 | 说明 |
|---|---|---|
| `hq.auth.lockout.max-failures` / `HQ_AUTH_LOCKOUT_MAX_FAILURES` | `5` | 窗口内连续失败阈值 |
| `hq.auth.lockout.window-seconds` / `HQ_AUTH_LOCKOUT_WINDOW_SECONDS` | `900` | 失败计数窗口 |
| `hq.auth.lockout.lock-seconds` / `HQ_AUTH_LOCKOUT_LOCK_SECONDS` | `900` | 锁定 TTL |

- 键：`auth:fail:{username}`（计数，首次设 TTL）、`auth:lock:{username}`（锁定标记，TTL=lock-seconds）。
- 失败达阈值：写锁并清计数；成功登录：清除计数与锁。
- 锁定期内登录（即使口令正确）返回 HTTP 429 `code=42901` + `Retry-After` 剩余秒数。
- Redis 不可用：放行并告警（避免整站无法登录），由 APISIX 边缘限流与告警兜底。

## 3. 按账号 / 手机号限频

`RateLimiter` 固定窗口 Redis 计数（`rl:{scope}:{bucket}`）：

| 配置 / env | 默认 | 作用点 | 键 |
|---|---|---|---|
| `hq.rate-limit.auth-account-per-minute` / `HQ_RL_AUTH_ACCOUNT_PER_MIN` | `20/min` | `/auth/login`、`/auth/register` 按 username | `rl:auth:acct:{username}:{minute}` |
| `hq.rate-limit.account-action-per-minute` / `HQ_RL_ACCOUNT_ACTION_PER_MIN` | `60/min` | `/me/bindings/*` 自助绑定按 uid | `rl:acct:action:{uid}:{minute}` |
| `hq.rate-limit.phone-per-hour` / `HQ_RL_PHONE_PER_HOUR` | `10/hour` | `bindPhone` 按手机号 | `rl:phone:{phone}:{hourBucket}` |

- 超限：HTTP 429 `code=42901` + `Retry-After`（窗口剩余秒数）。
- 归一口径：username/uid/phone 去空格转小写；手机号先做格式校验再限频。
- 注：边缘 APISIX 的 `limit-count` 仍是第一道 IP 限流；本层防单账号/单手机号绕过 IP 轮换。

## 4. 每日短信 / 邮件额度（notify，runtime 范围）

已协同落地（runtime notify 配置）：`NOTIFY_MAIL_DAILY_LIMIT` / `NOTIFY_SMS_DAILY_LIMIT` / `NOTIFY_SMS_USER_DAILY_LIMIT` / `NOTIFY_MAIL_USER_DAILY_LIMIT` 默认已从 `0`（不限）改为安全非零值（均可通过 env 覆盖，`<=0` 才表示不限）：

```bash
NOTIFY_MAIL_DAILY_LIMIT=5000        # 全局邮件日上限
NOTIFY_MAIL_USER_DAILY_LIMIT=50     # 单用户邮件日上限
NOTIFY_SMS_DAILY_LIMIT=500          # 全局短信日上限
NOTIFY_SMS_USER_DAILY_LIMIT=20      # 单用户短信日上限
```

- 生产成本熔断口径 `<=0 不限` 保留为显式逃生阀，但默认值必须非零；上线前需由部署环境注入/确认。
- notify 现有 `CircuitBreaker` 已按全局 + 单用户（`rl:{mail|sms}:user:{uid}:{yyyyMMdd}`）限流；按手机号维度在 biz-service 绑定面已限频（§3），短信发送侧如需按手机号日限额由 runtime 后续按需补充。

## 5. 可信代理与 XFF（ai-query，runtime 范围）

现状风险：`ai-query/app/api/routes.py:_client_ip()` 取 `X-Forwarded-For` **第一个值** 且无信任校验，客户端可伪造该头绕过每 IP LLM 日配额（docs/13 §二 第三方/模型代理）。要求：

1. 仅当 `request.client.host` 命中 `HQ_TRUSTED_PROXIES`（CIDR 列表，如 APISIX/Ingress Pod CIDR）时才解析 XFF；从右向左跳过可信代理，取第一个不可信地址作为 client IP；否则直接用 `request.client.host`。
2. APISIX 边缘应覆盖/清洗入站 `X-Forwarded-For`（或使用 `remote_addr` 变量），禁止透传客户端原始伪造值。
3. 按用户配额优先于 IP 配额：见 `docs/ops/llm-quota-uid.md`（`X-User-Id` 由网关验证 JWT 后注入）。

状态：@infra 已在 APISIX `/api/v1/ai/*` 剥离客户端 `X-User-Id` 并从已验证 JWT 注入 uid（`5f221ec`/`8c8b661`）；@runtime 已在 ai-query 落地 trusted-proxy XFF 右向左解析（`HQ_TRUSTED_PROXIES`，默认仅 loopback）与按用户配额；部署时需按集群注入真实 APISIX/Pod CIDR。

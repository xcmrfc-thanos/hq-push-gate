# 防滥用、可信代理与 LLM 配额治理

> 覆盖验证码、登录锁定、多维限频、通知渠道日限额、可信代理（`HQ_TRUSTED_PROXIES`）以及 `ai-query` 按用户/IP/全局 LLM 日配额。

## 1. 验证码（登录 / 注册）

`biz-service` 提供可插拔 `CaptchaVerifier`：

| `HQ_CAPTCHA_PROVIDER` | 行为 | 允许 profile |
|---|---|---|
| `none`（默认） | `NoopCaptchaVerifier` 旁路 | 仅 dev/staging；**prod 启动失败** |
| `turnstile` | Cloudflare Turnstile 兼容 `siteverify` form 校验 | dev/prod（prod 必选） |

环境变量：`HQ_CAPTCHA_PROVIDER=turnstile`、`HQ_TURNSTILE_SECRET`、`HQ_TURNSTILE_VERIFY_URL`、`HQ_CAPTCHA_TIMEOUT_MS=3000`。
token 字段兼容 `captcha_token` / `captchaToken` / `turnstile_token` / `cf-turnstile-response`；失败返回 HTTP 400 `code=40010`（校验服务不可达 fail-closed）。

## 2. 账号锁定（登录失败）

Redis 计数 + TTL，多副本共享：
- `HQ_AUTH_LOCKOUT_MAX_FAILURES=5`、`HQ_AUTH_LOCKOUT_WINDOW_SECONDS=900`、`HQ_AUTH_LOCKOUT_LOCK_SECONDS=900`。
- 键：`auth:fail:{username}`、`auth:lock:{username}`；锁定期间登录返回 HTTP 429 `code=42901` + `Retry-After`。
- 成功登录清除计数与锁；Redis 不可用时放行并由边缘 APISIX 限流与告警兜底。

## 3. 按账号 / 手机号限频

`RateLimiter` 固定窗口 Redis 计数（超限返回 HTTP 429 `code=42901` + `Retry-After`）：

| env | 默认 | 作用点 | 键 |
|---|---|---|---|
| `HQ_RL_AUTH_ACCOUNT_PER_MIN` | `20/min` | `/auth/login`、`/auth/register` | `rl:auth:acct:{username}:{minute}` |
| `HQ_RL_ACCOUNT_ACTION_PER_MIN` | `60/min` | `/me/bindings/*` | `rl:acct:action:{uid}:{minute}` |
| `HQ_RL_PHONE_PER_HOUR` | `10/hour` | `bindPhone` | `rl:phone:{phone}:{hourBucket}` |

## 4. 每日短信 / 邮件默认安全额度（`notify`）

`services/notify/internal/config/config.go` 默认值均为非零安全额度（`<=0` 才表示不限）：
- `NOTIFY_MAIL_DAILY_LIMIT=5000`、`NOTIFY_MAIL_USER_DAILY_LIMIT=50`
- `NOTIFY_SMS_DAILY_LIMIT=500`、`NOTIFY_SMS_USER_DAILY_LIMIT=20`

## 5. 可信代理与防 XFF 伪造（`ai-query`）

实现：`services/ai-query/app/infrastructure/trusted_proxy.py`。仅当直连对端命中 `HQ_TRUSTED_PROXIES` 时，才从右向左剥离可信代理并采信 `X-Forwarded-For` 与身份头：

| 环境变量 | 默认 | 说明 |
|---|---|---|
| `HQ_TRUSTED_PROXIES` | `127.0.0.1,::1` | 逗号分隔的 IP/CIDR（`overlays/{staging,prod}` 通过 `patch-ai-trusted-proxies.yaml` 覆盖为集群 Pod CIDR + loopback，禁止 `0.0.0.0/0`） |
| `HQ_USER_HEADER` | `X-User-Id` | APISIX 在 JWT 验签后剥离伪造头并注入的合法 UUIDv7 用户 ID |
| `HQ_JWT_SECRET` | 空 | 配置后校验 Bearer JWT HS256 签名、`typ=access`、`exp` 与 `uid` claim |

## 6. 按用户 LLM 日配额（全局 / 每 IP / 每用户）

`biz-service` 签发的 `access_token` 固定包含 `sub` / `uid`（UUIDv7）、`typ=access`、`key=hqweb-key`、`jti`、`exp`。APISIX `/api/v1/ai/*` 剥离入站伪造头后注入可信 `X-User-Id`（详见 [apisix-gateway.md](apisix-gateway.md)）。

`ai-query` 的 LLM 网关在每次调用前按 CST 日界执行原子配额检查：

| 环境变量 | 默认 | Redis 键 |
|---|---|---|
| `LLM_DAILY_GLOBAL` | `2000` | `llm:quota:global:{YYYYMMDD}` |
| `LLM_DAILY_PER_IP` | `50` | `llm:quota:ip:{ip}:{YYYYMMDD}` |
| `LLM_DAILY_PER_USER` | `100` | `llm:quota:user:{uid}:{YYYYMMDD}` |

- 键 TTL 至 CST 次日零点；超限返回 HTTP 429 `code=42901` + `Retry-After`（距 CST 午夜秒数）。
- 用户切换 IP 仍受每用户额度约束；无可信身份时仅受全局与可信代理 IP 配额约束。
- 验证：经网关带合法 access token 调用 `POST /api/v1/ai/parse`（`{"q":"..."}`）并附伪造 `X-User-Id`，配额仍归属 token 对应的 `uid`。

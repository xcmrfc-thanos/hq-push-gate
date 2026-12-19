# 按用户 LLM 日配额：uid 透传契约（biz-service → 网关 → ai-query）

> 解决 docs/13 §二「第三方/模型代理」缺口：`ai-query` 目前只有全局 + 每 IP LLM 日配额，IP 取自可伪造的 XFF；
> 目标是由网关验证 JWT 后把可信 `uid` 透传给 `ai-query`，按用户维度限额（runtime 实现 ai-query 消费侧）。

## 1. JWT claim 契约（biz-service 已提供）

`POST /api/v1/auth/login`、`/register`、`/refresh` 返回的 `access_token`（HS256）固定包含：

| claim | 值 | 说明 |
|---|---|---|
| `sub` | 用户 UUIDv7 字符串 | 主体 |
| `uid` | 与 `sub` 相同的 UUIDv7 字符串 | 与 ws-gateway / APISIX / ai-query 对齐的用户标识 |
| `typ` | `access` | 必须校验为 `access`（refresh token 不得当 access 使用） |
| `key` | `hqweb-key`（`HQ_JWT_CONSUMER_KEY`） | 与 APISIX jwt-auth consumer 对齐 |
| `jti` | UUID | access 吊销黑名单键 |
| `exp` / `iat` | 2h 有效 | 过期校验 |

`TokenServiceTest` 固定了上述 claim 契约；biz-service 无其他用户标识格式。

## 2. 网关到 ai-query 的私有头契约

- 规范头：`X-User-Id: <uid>`（小写 UUIDv7 字符串）。
- **只允许网关在 jwt-auth 验证通过后写入**；APISIX `/api/v1/ai/*` 路由必须：
  1. 先剥离客户端传入的 `X-User-Id`（以及 `X-Authenticated-User` 等任何别名，防伪造）；
  2. 校验 JWT（现有 `jwt-auth: {}`，`typ=access` + 签名 + exp）；
  3. 从已验证 JWT payload 提取 `uid`，写入 `X-User-Id` 再转发给 `ai-query`（实现方式由 infra 选择：APISIX Lua/serverless 插件或边缘网关逻辑）。
- `ai-query` 消费口径（runtime 实现）：
  - 仅当请求来自受信网关/内部网段且 `X-User-Id` 通过 UUID 格式校验时，视为可信 uid；
  - 否则忽略该头并回退现有全局 + 可信代理 IP 配额（见 `docs/ops/anti-abuse.md` §5）；
  - 配额键建议：`llm:quota:user:{uid}:{yyyyMMdd}`（CST 日界，TTL 到 CST 午夜，与现有 `llm:quota:global:{date}` / `llm:quota:ip:{ip}:{date}` 并列），
    超限返回 HTTP 429 `code=42901` + `Retry-After`=距 CST 午夜秒数（docs/11 §3.3）；
  - 配额上限建议 env `LLM_DAILY_PER_USER`（例如 50/日，可配置，0=不限）；全局上限保留兜底。

## 3. 验证清单

1. 用开启的网关发 `POST /api/v1/ai/parse`（带用户 access token）：`ai-query` 日志/计数应出现 `llm:quota:user:{uid}:{date}` 递增；伪造请求头 `X-User-Id: other` 不应改变归属。
2. 不带/带伪造 `X-User-Id` 的直连（非网关）请求应回退到 IP 配额或被拒绝。
3. 超过 `LLM_DAILY_PER_USER` 后返回 429 + 正确 `Retry-After`；其他用户不受影响。
4. 网关 `/api/v1/admin/*` 公网 403 阻断保持有效（docs/13 P0-1）。

## 4. 分工与状态（2026-12-19）

| 面 | 归属 | 状态 |
|---|---|---|
| 登录/换发 JWT 含 `uid` + `typ=access`，测试固定 | biz-service | ✅ 本分支已满足（`TokenService` / `TokenServiceTest`） |
| APISIX 剥离入站 `X-User-Id` 并从已验证 JWT 注入 | infra | ✅ 已实现（`deploy/apisix/apisix.yaml` + `deploy/k8s/50-edge/apisix-routes.yaml`，`serverless-post-function`，commit 8c8b661） |
| ai-query 读取可信 `X-User-Id` + `llm:quota:user:*` 配额 | runtime | 已通过 board 上报（`@runtime`），并同步 `docs/ops/anti-abuse.md` §5 可信代理要求 |

# 密钥与凭据轮换手册（应用层 + 边缘网关）

> 覆盖：JWT `kid` 密钥环、`X-Internal-Token` 双令牌、`HQ_MASTER_KEYS` AES-256-GCM 主密钥环、边缘网关宽限窗口与 S3/TLS/DB 相邻凭据轮换。
> 规范来源：[05-security-and-api.md](../../architecture/05-security-and-api.md)。

## 1. 总原则

- 仓库零真实凭据；所有密钥仅经 env / K8s Secret（生产建议 External Secrets 或 Vault）注入。
- `HQ_PROFILE=prod` 下启动 fail-closed 门禁：
  - JWT 密钥不得为空、不得为开发默认值、长度 ≥ 32 字节；
  - `HQ_INTERNAL_TOKEN`（及 `HQ_INTERNAL_TOKEN_PREVIOUS`）不得为空或开发默认值；
  - `HQ_MASTER_KEYS` 必须至少包含 1 个可解析的 32 字节 hex 密钥，否则快速失败并拒绝明文写入 `api_developer_config.app_secret` 与 `user_webhook_endpoint.secret`。

## 2. JWT 签名密钥环（HS256，`kid`）

`biz-service` 始终使用**首个（最新）**密钥签发并带 JWS header `kid`，验签按 `kid` 选钥并兼容无 `kid` 旧 token：

```yaml
# 方式 A：显式密钥环（推荐）
HQ_JWT_KEYS: "k2=<new-secret-32+bytes>,k1=<old-secret-32+bytes>"
# 方式 B：单钥 + 灰度旧钥
HQ_JWT_SECRET: "<new-secret-32+bytes>"
HQ_JWT_KEY_ID: "k2"
HQ_JWT_SECRET_PREVIOUS: "<old-secret-32+bytes>"
HQ_JWT_PREVIOUS_KEY_ID: "k1"
```

### 边缘网关（APISIX `3.21` + `ws-gateway`）协同轮换步骤

APISIX consumer `hqweb` 的 `jwt-auth` 按单 consumer 单 `secret` 配置，双钥宽限发生在 `biz-service` 验签侧。推荐最小中断轮换流程：

1. 生成新密钥（≥32 字节）：`openssl rand -hex 32`。
2. 在 `biz-service` 配置 `HQ_JWT_KEYS=k2=<new>,k1=<old>` 且暂保持旧钥签发（滚动重启，此时可同时验新旧钥）。
3. 选择低峰窗口，同一变更窗口内同步更新：
   - APISIX consumer `hqweb` 的 `secret` 为新密钥并重载；
   - `ws-gateway` 的 `WS_GATEWAY_JWT_SECRET` 为新密钥并滚动重启；
   - `biz-service` 切换为新钥 `k2` 签发并滚动重启。
4. 过渡期影响：旧 access token 在 ≤2h 剩余 TTL 内首次请求 401 后，客户端自动经匿名 `POST /api/v1/auth/refresh`（`biz-service` 仍验 `k1`）换发新 token 自愈；WS 客户端经 **`POST /api/v1/auth/ws-ticket`** 重新换票重连。
5. 观察 401 与 WS 握手指标 24h 后移除旧钥 `k1` 并再次滚动重启。

## 3. 内部服务令牌双令牌轮换（`X-Internal-Token`）

`biz-service` 入站同时接受 `HQ_INTERNAL_TOKEN` 与 `HQ_INTERNAL_TOKEN_PREVIOUS`（出站始终使用当前值）；公网 `/api/v1/admin/*` 仍由 APISIX 显式 403 阻断。

1. 在 `biz-service` 注入 `HQ_INTERNAL_TOKEN=<new>` 与 `HQ_INTERNAL_TOKEN_PREVIOUS=<old>`。
2. 逐个更新内部调用方（`notify`、`ws-gateway`、`hq-gateway`、运维脚本）为 `<new>`。
3. 确认无旧口令请求后移除 `HQ_INTERNAL_TOKEN_PREVIOUS` 并滚动重启。

## 4. `HQ_MASTER_KEYS` 主密钥轮换（AES-256-GCM）

Go `secretx` / Java `SecretBox` / Python `secrets` 共享密文格式 `v1:<kid>:<base64url(nonce||ct||tag)>`，`HQ_MASTER_KEYS="k2=<newhex64>,k1=<oldhex64>"` 首个加密、其余仅解密：

1. 追加新 32 字节 hex 密钥至头部，按 `notify` → `ai-query` → `biz-service` 滚动重启。
2. 存量重加密后扫描四表确认无旧 `v1:k1:` 前缀：`notify_channel.config_enc`、`llm_provider.api_key_enc`、`api_developer_config.app_secret`、`user_webhook_endpoint.secret`。
3. 备份后移除旧钥（移除不可逆）。

## 5. 历史明文密钥回填

`notify` 对非 `v1:` 前缀的 `app_secret` fail-closed 拒绝；可通过幂等管理端点回填（需 ADMIN JWT 或 `X-Internal-Token`）：

```bash
curl -X POST -H "X-Internal-Token: $HQ_INTERNAL_TOKEN" \
  https://<biz-admin-host>/api/v1/admin/secrets/backfill
```

## 6. 相邻凭据轮换与检查清单

- **TLS 证书**：`cert-manager` 自动续期（`renewBefore: 360h`），见 [cert-tls.md](cert-tls.md)。
- **S3 凭据**：优先迁移至 EKS IRSA；静态密钥轮换时先建新 IAM Key、更新 Secret 并滚动相关 CronJob/Flink。
- **DB 口令**：由 AWS Secrets Manager 或 CNPG 托管，同步更新 `backup-secrets`/`migrate-secrets`/`app-secrets`。
- **周期建议**：每 90 天轮换 JWT 与内部令牌，每 180 天轮换 `HQ_MASTER_KEYS`；每次轮换前备份 Secret、记录变更审计并验证回滚路径。

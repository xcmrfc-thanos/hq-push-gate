# 密钥与凭据轮换手册（biz-service + 关联面）

> 覆盖：JWT 签名密钥环（kid 轮换）、内部服务令牌双令牌轮换、`HQ_MASTER_KEYS` 主密钥环与 prod fail-closed 门禁。
> 契约来源：docs/11 §7.2/§7.3、docs/13 §四「密钥管理」。

## 1. 总原则

- 仓库零真实凭据；所有密钥仅经 env / K8s Secret（生产建议 External Secrets 或 Vault 注入 `app-secrets`）提供。
- `HQ_PROFILE=prod` 下启动门禁：
  - `TokenService` / `JwtKeyRing`：JWT 密钥不得为空、不得为 `dev-jwt-secret`、长度必须 ≥ 32 字节；
  - `InternalTokenService`：`HQ_INTERNAL_TOKEN` 不得为空或 `dev-internal-token`（`HQ_INTERNAL_TOKEN_PREVIOUS` 亦不得为 dev 默认值）；
  - `SecretsStartupValidator`：`HQ_MASTER_KEYS` 必须可解析（至少 1 个 32 字节 hex 密钥），否则进程快速失败；
  - `DeveloperService` / `WebhookEndpointService`：即使绕过启动门禁，prod 下主密钥不可用也拒绝明文写入 `api_developer_config.app_secret` 与 `user_webhook_endpoint.secret`，返回 503 `50311`（dev 环境保留旧明文兼容仅用于本机联调）。

## 2. JWT 签名密钥轮换（kid 密钥环）

biz-service 支持密钥环并始终用**首个（最新）**密钥签发，JWS header 带 `kid`；验签按 `kid` 选钥，并兼容无 `kid` 的历史 token（依次尝试环内密钥）：

```yaml
# 方式 A：显式密钥环（推荐，支持多旧钥灰度）
HQ_JWT_KEYS: "k2=<new-secret-32+bytes>,k1=<old-secret-32+bytes>"
# 方式 B：单钥 + 灰度旧钥（application.yml 默认映射）
HQ_JWT_SECRET: "<new-secret-32+bytes>"
HQ_JWT_KEY_ID: "k2"
HQ_JWT_SECRET_PREVIOUS: "<old-secret-32+bytes>"
HQ_JWT_PREVIOUS_KEY_ID: "k1"
```

步骤：
1. 生成新密钥（≥32 字节，勿提交仓库）：`openssl rand -hex 32`（APISIX/ws-gateway 如用字符串密钥则保持与其约定格式一致）。
2. 先在 **biz-service** 配置新钥为签发钥、旧钥保留在密钥环（`HQ_JWT_KEYS` 或 `HQ_JWT_SECRET*`），滚动重启所有副本；此时新签发 token 带新 `kid`，旧 token 仍在宽限期可验。
3. 同步更新其他验签方（APISIX `jwt-auth` consumer secret、ws-gateway `WS_GATEWAY_JWT_SECRET`）使其接受新钥；若其只支持单密钥，则需在低峰窗口切换并接受最长 2h（access token TTL）旧 token 失效/强制重新登录——**APISIX/ws-gateway 双钥能力属 infra/runtime 范围，已上报**。
4. 等待超过 access token 有效期（2h）+ 边缘缓存刷新周期，确认无旧 `kid` token 流量后，从密钥环移除旧钥并再次滚动；refresh token 最长 14 天，若需立即作废旧 refresh，可对相关用户执行 `POST /api/v1/auth/logout` 或按 uid 删除 Redis `refresh:{uid}`（吊销会随重新登录/刷新自然收敛）。
5. 验证：新登录响应 token header `kid` 为新值；旧 token 在宽限期仍可调用 `/api/v1/*`；移除旧钥后旧 token 返回 401。

> 说明：`TokenService` 的 refresh token 单次使用轮换（`refresh:{uid}=sha256|fid`）与 reuse 检测会吊销整个会话族，轮换密钥不改变该语义。

## 3. 内部服务令牌双令牌轮换（`X-Internal-Token`）

biz-service 入站校验同时接受当前与灰度旧令牌：

```yaml
HQ_INTERNAL_TOKEN: "<new-token>"
HQ_INTERNAL_TOKEN_PREVIOUS: "<old-token>"   # 可选，灰度结束移除
```

顺序（零停机）：
1. 在 biz-service 部署 `HQ_INTERNAL_TOKEN=<new>` + `HQ_INTERNAL_TOKEN_PREVIOUS=<old>`（`/api/v1/admin/*` 两个口令均可用）。
2. 更新所有调用 biz-service 管理面的客户端/网关为 `<new>`（`apps/admin` 本地保存的 `X-Internal-Token` 需运维人员重新输入；公网 `/api/v1/admin/*` 仍由 APISIX 403 阻断）。
3. 同步更新所有内部面校验方/发送方（notify `NOTIFY_INTERNAL_TOKEN`、ws-gateway、hq-gateway 等，属 runtime/infra 范围）为 `<new>`；出站调用（biz→notify、biz→hq-gateway）始终使用 `HQ_INTERNAL_TOKEN` 当前值。
4. 确认无旧口令请求后移除 `HQ_INTERNAL_TOKEN_PREVIOUS` 并滚动重启。

## 4. `HQ_MASTER_KEYS` 主密钥轮换（AES-256-GCM 密文）

格式 `v1:<kid>:<base64url(nonce||ct||tag)>`，三端（Go secretx / Java SecretBox / Python secrets）同格式；`HQ_MASTER_KEYS="k2=<newhex64>,k1=<oldhex64>"` 首个为加密钥、其余仅解密（与 docs/11 §7.2 一致）：
1. 生成新 32 字节 hex：`openssl rand -hex 32`，头部追加 `k2=<new>,k1=<old>`。
2. 按 notify → ai-query → biz-service 滚动重启（各服务读取同一 Secret；滚动期间新旧密文并存）。
3. 存量重加密：管理端更新渠道/开发者配置触发以新钥重写，或读时懒重写（业务侧已支持读取后重新加密路径按需补充）。
4. 扫描三表确认无旧 `v1:k1:` 前缀（`notify_channel.config_enc`、`llm_provider.api_key_enc`、`api_developer_config.app_secret`、`user_webhook_endpoint.secret`）后从 `HQ_MASTER_KEYS` 移除旧钥；移除不可逆，需先备份。
5. 生产 `HQ_MASTER_KEYS` 缺失时 biz-service 启动即失败（`SecretsStartupValidator`），不再出现明文落库。

## 5. 历史明文密钥回填（notify 切流前必做）

notify 已对 `api_developer_config.app_secret` fail-closed（非 `v1:` 前缀直接拒绝）；biz-service 提供幂等回填管理接口（需 ADMIN JWT 或 `X-Internal-Token`）：

```bash
curl -X POST -H "X-Internal-Token: $HQ_INTERNAL_TOKEN" \
  https://<biz-admin-host>/api/v1/admin/secrets/backfill
# => {"code":0,"msg":"ok","data":{"developer_config_updated":N,"webhook_endpoint_updated":M}}
```

- 使用当前 `HQ_MASTER_KEYS` 首个 KID 加密存量 `api_developer_config.app_secret` 与 `user_webhook_endpoint.secret`（仅扫描非 `v1:` 行，条件更新 `NOT LIKE 'v1:%'`，幂等）。
- `HQ_MASTER_KEYS` 未配置时返回 503/`50311`，不写明文；操作写入 `admin_audit_log`（action=`backfill_plaintext_secrets`）。
- 执行顺序：部署新 biz-service 并注入 `HQ_MASTER_KEYS` → 调用回填接口确认 updated 数 → 再部署/切流 notify 新版本 → 用 SQL 复核无明文残留：
  ```sql
  SELECT count(*) FROM api_developer_config WHERE app_secret NOT LIKE 'v1:%';
  SELECT count(*) FROM user_webhook_endpoint WHERE secret IS NOT NULL AND secret <> '' AND secret NOT LIKE 'v1:%';
  ```
- 回填后按 §4 步骤继续主密钥轮换/存量重加密。

## 6. Secret 来源与审计

- K8s `app-secrets`（`deploy/k8s/10-config/infra.yaml`）仅提供键名骨架，值由流水线/External Secrets/Vault 注入；禁止提交真实值。
- 轮换操作记录到变更系统；`admin_audit_log` 审计管理员操作（operator=真实管理员或 internal-token）。
- 建议定期演练：每 90 天轮换 JWT/内部令牌，每 180 天轮换主密钥；轮换后用 `curl /actuator/health` 与登录/换发/管理面连通性回归。

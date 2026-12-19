# 网关/边缘侧密钥轮换宽限说明（配合 biz-service `docs/ops/secrets-rotation.md`）

> 归属：infra（APISIX 网关配置/边缘） + runtime（ws-gateway/notify 等消费方）；biz-service 侧密钥环与双令牌实现见 `docs/ops/secrets-rotation.md`。仓库不保存任何真实密钥，轮换材料由流水线/Secret 注入。

## 1. JWT 签名密钥（HS256，`HQ_JWT_KEYS`/`kid`）

biz-service 已支持：
- 签发用最新钥，JWS header 带 `kid`；验签按 `kid` 选钥并兼容无 `kid` 旧 token；
- `HQ_JWT_KEYS=k2=<new>,k1=<old>`（或 `HQ_JWT_SECRET`+`HQ_JWT_SECRET_PREVIOUS`）双钥宽限；
- 登录/refresh 签发 access token 固定 claims：`sub`/`uid`/`typ=access`/`key=hqweb-key`/`jti`/`exp`。

APISIX 现状与约束：
- consumer `hqweb` 的 `jwt-auth` 配置为单 `key: hqweb-key` + 单 `secret`（APISIX 3.13 jwt-auth 每 consumer 单密钥；本轮未引入外部鉴权服务）；
- K8s `ApisixRoute` 的 `jwtAuth.key` 显式 pin `hqweb-key`，standalone 路由使用 `jwt-auth: {}`（按 payload `key` 匹配 consumer）；
- 因此**不能**在 APISIX 侧同时接受两个不同 secret；双钥宽限只发生在 biz-service 验签侧（含 refresh 换发）。

推荐零数据丢失/最小中断轮换步骤：
1. 生成新密钥（≥32 字节；与 APISIX 字符串密钥格式对齐）；
2. 在 biz-service 配置 `HQ_JWT_KEYS=k2=<new>,k1=<old>` 并保持 `HQ_JWT_KEY_ID=k1`（暂用旧钥签发）滚动重启 → 此时 biz-service 已能验新/旧密钥；
3. 选择低峰窗口，**同一变更窗口内**更新：
   - APISIX consumer `hqweb` 的 `secret` 为新密钥（standalone yaml / Helm 注入的 Secret，滚动重启或 reload）；
   - `ws-gateway` 的 `WS_GATEWAY_JWT_SECRET` 为新密钥并滚动重启；
   - biz-service 的 `HQ_JWT_KEY_ID=k2`（或调整 `HQ_JWT_KEYS` 顺序让新钥签发）滚动重启；
4. 过渡期影响：旧 access token 在 APISIX/ws-gateway 上验签失败（401/WS 握手失败），但 `/api/v1/auth/*` 免 JWT，客户端可用旧 refresh token（biz-service 仍接受 `k1` 验签，若 refresh token 也带 kid）调用 `/api/v1/auth/refresh` 换发新 key 签名的 access token 自愈；WS 客户端通过 `/api/v1/auth/ws-token` 重新换票重连。最坏影响为旧 access token 剩余 TTL（≤2h）内的首次请求 401，不发生数据错误；
5. 观察 401/WS 握手失败指标 24h，确认无旧 `kid` 流量后从 biz-service 密钥环移除 `k1` 并再次滚动；refresh token 最长 14 天，如需立即失效可调用 logout 或清理 Redis `refresh:{uid}`；
6. 回滚：保留旧密钥在 Secret/流水线密钥库，按相反顺序切回（APISIX/ws-gateway/biz 同一窗口）。

> 完全零中断的双密钥网关方案（待后续集群验证）：APISIX 支持自定义鉴权插件或双 consumer/双路由灰度（需验证多 consumer 同 key 行为与 APISIX Ingress Controller 对 `ApisixRoute` 多插件/consumer 的支持）；当前以 `refresh` 自愈 + 低峰窗口作为可落地基线。

## 2. 内部服务令牌（`X-Internal-Token`）

- biz-service 接受 `HQ_INTERNAL_TOKEN`（当前）与 `HQ_INTERNAL_TOKEN_PREVIOUS`（灰度旧值），出站始终使用当前值；
- APISIX 已对公网 `/api/v1/admin/*` 显式 403（`admin-deny`），内部管理调用仅集群内直连 biz-service，不受网关轮换影响；
- 轮换步骤：biz-service 同时配置新+旧 → 更新所有内部调用方（notify `NOTIFY_INTERNAL_TOKEN`、ws-gateway `WS_GATEWAY_INTERNAL_TOKEN`、hq-gateway、运维脚本/`apps/admin`）为当前值 → 确认无旧值请求后移除 `HQ_INTERNAL_TOKEN_PREVIOUS`；
- K8s Secret 骨架 `app-secrets`（`deploy/k8s/10-config/infra.yaml`，属 integrator/配置范围）需补充 `HQ_INTERNAL_TOKEN_PREVIOUS`/`HQ_JWT_SECRET_PREVIOUS` 键位时由发布流水线注入空值占位，禁止提交真实值。

## 3. `HQ_MASTER_KEYS`（AES-GCM 数据加密钥）

- 三端（Go secretx / Java SecretBox / Python secrets）共享格式 `k2=<newhex64>,k1=<oldhex64>`，首个加密、其余解密；
- 顺序：notify → ai-query → biz-service 滚动重启（共用同一 Secret 更新）；存量密文扫描 `v1:k1:` 前缀清零后再移除旧钥（详见 biz-service 文档 §4）；
- 本仓库 `app-secrets.HQ_MASTER_KEYS`/`llm-credentials` 仅键名骨架，值由流水线注入；禁止把真实密钥写入 yaml/文档。

## 4. 证书与 S3/DB 凭据（相邻轮换）

- TLS 证书：cert-manager 自动续期（`deploy/k8s/50-edge/cert-manager.yaml`，`renewBefore: 360h`），无需人工改 APISIX PEM；到期/失败告警见 `docs/ops/cert-tls.md`；
- S3 凭据：`backup-s3-credentials` / `flink-s3-credentials` 轮换时先建新 IAM Access Key（或切 IRSA），更新 Secret 后滚动相关 CronJob/Flink；CNPG barmanObjectStore 读取 Secret 变更需确认 operator 重载或重启 cluster；
- DB 口令：由 AWS Secrets Manager（Terraform `manage_master_user_password`）或 CNPG 管理，轮换后同步更新 `backup-secrets`/`migrate-secrets`/`app-secrets` 对应键。

## 5. 检查清单（每次轮换）
- [ ] 变更前备份当前 Secret 版本（加密存储，不入库）；
- [ ] biz-service 双钥/双令牌已滚动完成（所有副本）；
- [ ] APISIX/ws-gateway 同步切换到新密钥并验证登录/刷新/AI 路由/WS 连接；
- [ ] 观察 401、`auth_refresh`、WS 连接失败、AI 429 指标 24h；
- [ ] 清理旧密钥/旧令牌并验证旧 token 401；
- [ ] 记录轮换时间、操作人、回滚密钥存放位置（变更审计）。

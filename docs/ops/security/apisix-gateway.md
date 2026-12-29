# APISIX 网关加固配置

## 1. 架构与配置口径

| 能力 | standalone `deploy/apisix/apisix.yaml` | K8s `deploy/k8s/50-edge/` | 说明 |
|---|---|---|---|
| 上游健康检查 | 顶层 `upstreams:` 定义 active HTTP `/healthz` + passive | `apisix-upstreams.yaml` 中每服务 `ApisixUpstream.healthCheck` | 被动健康检查仅将 **5xx**（`500/502/503/504`）判为不健康，**禁止包含 `429`**（避免限流误摘除健康节点） |
| 全局指标采集 | 顶层 `global_rules:` 启用 `prometheus` 插件 | `apisix-global-rules.yaml`（`ApisixGlobalRule/global-prometheus`） | 统一采集全量路由指标（`prefer_name: true`） |
| 插件复用 | 顶层 `plugin_configs:`（`limit-20`/`limit-60`/`limit-120`/`jwt-limit-20`/`jwt-limit-120`/`deny-403`） | `ApisixPluginConfig`（`limit-20`/`limit-120`，`routes/auth-rest.yaml`） | 统一限流、鉴权与拒绝策略，去重重复内联配置 |
| 高可用与并发 | 单机 Compose（`apache/apisix:3.21.0-debian`） | `apisix-helm-values.yaml`：`replicaCount: 3`、`PDB minAvailable: 2`、`workerConnections: 65536` | 支撑多副本容灾与高并发长连接 |
| 超时 | `timeout` `connect/send/read`（AI read 90s、WS 3600s） | `ApisixUpstream.timeout` 同口径 | 防止慢上游耗尽网关连接；WS 长连接不沿用短读超时 |
| 重试 | `biz-service-noretry`（`retries: 0`）与 `biz-service`（`retries: 1`） | 同名独立 Service + `ApisixUpstream` | 匿名认证、`ws-ticket`、`logout`、`open-api`、`ai-query`、`ws`、`notify` 回调均严格 `retries: 0` |
| 多副本限流 | `limit-count.policy: redis`（`redis_host: redis`） | `redis_host: redis-hq-master.ns-infra.svc` | Redis 共享计数，`allow_degradation: true` 保证短暂故障时降级放行 |
| 保留边界 | `/api/v1/admin/*` 与 `/internal/*`（除 `/internal/hooks/*`）显式 403 | 同步保留 | 仅暴露规范路径，不包含历史短路径或旧票据路径 |

## 2. 路由矩阵（与 `apisix.yaml` 及 `50-edge/routes/` 严格一致，共 18 条同步路由）

> 由 `python3 scripts/security/check-apisix-sync.py` 强制校验（`18 routes, 8 upstreams, 0 passive 429, 0 forbidden paths`）。

| 路径 | 上游 | 鉴权 | 重试 |
|---|---|---|---|
| `/api/v1/auth/*` | `biz-service-noretry` | 匿名（20/min/IP） | 0 |
| `POST /api/v1/auth/ws-ticket` | `biz-service-noretry` | JWT（`jwt-limit-20`） | 0 |
| `POST /api/v1/auth/logout` | `biz-service-noretry` | JWT（`jwt-limit-20`） | 0 |
| `/api/v1/admin`、`/api/v1/admin/*` | `blackhole` | 公网 403 | — |
| `/open/v1/*` | `biz-service-noretry` | AK/SK 防重放（120/min/IP） | 0 |
| `/api/v1/ai/scores/*` | `ai-query` | JWT（120/min/IP） | 0 |
| `/api/v1/ai/*` | `ai-query` | JWT + 注入可信 `X-User-Id`（30/min/IP） | 0 |
| `/api/v1/rum` | `rum-collector` | 匿名（120/min/IP） | 1 |
| `/api/v1/scores/*` | `biz-service` | JWT（`limit-120`） | 1 |
| `/api/*` | `biz-service` | JWT（`jwt-limit-120`） | 1 |
| `/ws` | `ws-gateway` | `ws-gateway` 校验（`limit-conn: 100`、`limit-req: 5`；`tk_` 票据优先，兼容 JWT） | 0 |
| `/internal/hooks/*` | `notify` | 服务商签名校验（60/min/IP） | 0 |
| `/internal`、`/internal/*` | `blackhole` | 公网 403 | — |
| `/status`、`/status/*` | `status-page` | 匿名 | 1 |
| `/*` | `web` | 匿名 | 1 |

> 仅保留 `/api/v1/ai/*` 完整前缀与 `POST /api/v1/auth/ws-ticket`；网关与前端均已移除历史短路径与旧票据端点。

## 3. 可信 `X-User-Id` 注入（LLM 按用户配额契约）

`/api/v1/ai/*` 挂载 `jwt-auth`（`header: Authorization`, `query: jwt`, `cookie: jwt`, `hide_credentials: false`）与 `serverless-post-function`：

1. **剥离伪造头**：清除客户端传入的 `X-User-Id`、`X-User-ID`、`X-Authenticated-User`、`X-Auth-User`、`X-Forwarded-User`、`X-Uid`。
2. **提取已验证 JWT**：依次从 `Authorization: Bearer`、URL 查询参数 `jwt`、Cookie `jwt` 提取 token，解码 payload 校验 `obj.typ == "access"`（非 access 返回 401 `code=40101`）。
3. **注入可信头**：提取 `uid`（缺省回退 `sub`），校验为 8~64 位 hex/`-` 字符串后写入单一 `X-User-Id`。

配额消费端与 `HQ_TRUSTED_PROXIES` 详见 [anti-abuse.md](anti-abuse.md)。

## 4. 验证

```bash
# 伪造 X-User-Id 不应生效（POST /api/v1/ai/parse 入参为 {"q":"..."}）
curl -s -X POST https://api.hqpush.example.com/api/v1/ai/parse \
  -H "Authorization: Bearer <access_token>" \
  -H "X-User-Id: 00000000-0000-0000-0000-000000000000" \
  -H 'content-type: application/json' -d '{"q":"涨幅大于3%的沪深主板股票"}'

# 无 token 请求应由 jwt-auth 返回 401
curl -s -o /dev/null -w '%{http_code}\n' -X POST https://api.hqpush.example.com/api/v1/ai/parse \
  -H 'content-type: application/json' -H 'X-User-Id: forged' -d '{"q":"test"}'

# 静态渲染校验
kubectl kustomize deploy/k8s/50-edge >/dev/null && echo kustomize-ok
```

## 5. 边缘与运行时协同配置

1. **WS 网关超时**：standalone 与 K8s `ws-gateway` upstream 的 `read/send=3600s`，大于 `WS_GATEWAY_PING_INTERVAL=30s` 与 `READ_TIMEOUT=90s`。
2. **`HQ_TRUSTED_PROXIES`**：`deploy/k8s/20-workloads/ns-ai.yaml` 基础默认 `127.0.0.1,::1`；`overlays/staging` 与 `overlays/prod` 通过 `patch-ai-trusted-proxies.yaml` 覆盖为真实集群 Pod CIDR + loopback，禁止使用 `0.0.0.0/0`。
3. **RUM 匿名上报**：精确路径 `/api/v1/rum` 透传 `OPTIONS` 预检由 `rum-collector` 返回 CORS 头；`RUM_ALLOWED_ORIGINS` 生产禁止 `*`。
4. **节点 `nofile`/`sysctl`**：详见 [ws-capacity.md](../deploy/ws-capacity.md)。

## 6. 回滚

- standalone：回退 `deploy/apisix/apisix.yaml` 并重启 APISIX 容器。
- K8s：`git revert` 后执行 `kubectl apply -k deploy/k8s/50-edge`。

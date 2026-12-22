# APISIX 网关加固配置（docs/13 一「API 网关」）

## 1. 改造内容

| 能力 | standalone `deploy/apisix/apisix.yaml` | K8s `deploy/k8s/50-edge/` | 说明 |
|---|---|---|---|
| 上游健康检查 | 每个业务 route 的 `upstream.checks`（active HTTP `/healthz` + passive） | `apisix-upstreams.yaml` 中每服务 `ApisixUpstream.healthCheck` | 健康检查失败节点自动摘除；`/healthz` 覆盖全部服务（含 web/status-page） |
| 超时 | `upstream.timeout` `connect/send/read`（AI read 90s、WS 3600s） | `ApisixUpstream.timeout` 同口径 | 防止慢上游耗尽网关连接；WS 长连接不沿用短读超时 |
| 重试 | `upstream.retries` + `retry_timeout` | `ApisixUpstream.retries` | 仅对幂等/安全路由开启 `retries: 1`；`auth-public`/`open-api`/`ai-query`/`ws`/`notify hooks` 显式 `retries: 0`（避免重复登录计数、AK/SK nonce 重放、LLM 重复计费、回调重复处理、WS 握手重复） |
| 多副本限流 | `limit-count.policy: redis`（`redis_host: redis`） | `limit-count.config.policy: redis`（`redis_host: redis-hq-master.ns-infra.svc`） | 共享计数：多副本额度不再随副本数线性放大；`allow_degradation: true` 保证 Redis 短暂故障时降级放行而非全站 503 |
| 保留语义 | `/api/v1/admin/*` 显式 403、`/internal/*` 显式 403、JWT、AK/SK、WS 路由不变 | 同步保留 | 改动仅追加 upstream 配置与限流策略 |

> K8s 侧 `ApisixUpstream` 以 Service 粒度共享配置：`biz-service` 的 `retries: 1` 会被其下所有路由继承，因此 `auth-public` / `open-api` 在 K8s 中无法仅靠路由级配置关闭重试（standalone 已按路由显式 `retries: 0`）。如需 K8s 同样按路由 0 重试，需为这些路由拆分独立 Service/Upstream；当前 biz-service 登录/开放接口保持幂等校验兜底，拆分登记为后续优化。

### 关于限流与连接限制
- `limit-count` 已切 Redis 共享计数：计数器 key 仍为 `remote_addr`（按 IP），窗口/阈值与改造前一致（auth 20/min、open 120/min、hooks 60/min、ai 30/min、rest 120/min）；
- Redis 需可达：APISIX 位于 `ns-push`，`network-policies.yaml` 已放行 `hq-tier=app` 命名空间访问 `ns-infra`；单机 compose 使用服务名 `redis:6379`；
- Redis 若启用密码：在部署流水线/Secret 中注入 APISIX `limit-count` 的 `redis_password`（仓库不写口令）；确认 Redis 8 连接数上限足够（每 APISIX 副本会建立连接池）；
- `limit-conn`（WS 单 IP 并发连接）仍是单节点本地计数（APISIX 连接级限制不共享跨副本状态），单实例连接上限由 ws-gateway 自身配置兜底；如需跨副本共享连接数，需在 ws-gateway 侧实现（或改用共享连接注册表）；
- 健康检查路径依赖各服务 `/healthz` 已实现（K8s 探针同路径）；若某服务健康检查失败率阈值需调整，改 upstream `checks` 即可。

## 2. 验证

```bash
# 静态解析（改完 yaml）
python3 - <<'PY'
import yaml
yaml.safe_load(open('deploy/apisix/apisix.yaml'))
for f in ['apisix-routes.yaml','apisix-upstreams.yaml','kustomization.yaml']:
    list(yaml.safe_load_all(open('deploy/k8s/50-edge/'+f)))
print('ok')
PY
kubectl kustomize deploy/k8s/50-edge >/dev/null && echo kustomize-ok

# 单机（启动 edge profile 后）
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:23010/healthz?  # 走 web 兜底
curl -s http://127.0.0.1:23010/api/v1/auth/login -X POST -d '{}' -H 'content-type: application/json' | head -c 200
# Redis 共享计数验证：连续请求 auth 接口超过 20 次（60s 窗口）应 429；重启 APISIX 后计数仍连续
for i in $(seq 1 25); do curl -s -o /dev/null -w '%{http_code} ' http://127.0.0.1:23010/api/v1/auth/login -X POST; done; echo
# 查看健康检查/上游状态（admin API 仅内网）
curl -s http://127.0.0.1:9180/apisix/admin/upstreams -H "X-API-KEY: $APISIX_ADMIN_KEY" | head -c 400
```

K8s 验证：
```bash
kubectl -n ns-query get apisixupstream biz-service -o yaml
kubectl -n ns-push get apisixroute -o wide
# 网关指标（ServiceMonitor 已开启）
curl -s http://<apisix-pod-ip>:9091/apisix/prometheus/metrics | grep -E 'apisix_http_status|upstream' | head
```

## 3. 回滚
- standalone：回退 `deploy/apisix/apisix.yaml` 并重启 apisix 容器；若 Redis 异常临时把 `policy` 改回 `local`（或设 `allow_degradation: true` 已可降级放行）；
- K8s：`git revert` 对应 commit 后 `kubectl apply -k deploy/k8s/50-edge`；`ApisixUpstream` 删除后控制器回退默认 upstream 行为。

## 4. 待外部环境验证
- 集群内 APISIX Ingress Controller 对 `ApisixUpstream` v2 CRD 的字段兼容（timeout/healthCheck/retries）需在目标集群 apply 时实测；
- Redis 共享计数在真实多副本负载下的连接数/延迟；
- 生产 Redis 认证口令注入与 ACL 收敛。

## 5.可信 X-User-Id 注入（LLM 按用户配额契约，`docs/ops/llm-quota-uid.md`）

`/api/v1/ai/*` 与单机短路径 `/ai/*`（Flink/K8s 无短路径）已接入 `serverless-post-function`（优先级晚于 `jwt-auth`/`proxy-rewrite`）与 `jwt-auth` 配合：

1. **剥离客户端伪造头**：请求进入时清除 `X-User-Id`、`X-User-ID`、`X-Authenticated-User`、`X-Auth-User`、`X-Forwarded-User`、`X-Uid`（`ngx.req.clear_header` 大小写不敏感）；
2. **从已验证 JWT 取 uid**：`jwt-auth` 校验签名/exp 失败时请求在进入上游前已返回 401；通过后 Lua 从 `Authorization: Bearer`（或 query `token`）解析 JWT payload，取 `uid`（缺省回退 `sub`；若带 `typ` 则必须为 `access`），校验 8~64 位 hex/`-` 后写入单一 `X-User-Id`；
3. 客户端伪造头/不带 token/refresh token 不会注入 uid；`ai-query` 按 runtime 实现仅信任网关来源的合法 UUID `X-User-Id`，否则回退 IP 配额。

配置位置：
- standalone：`deploy/apisix/apisix.yaml` 的 `ai-query-api`、`ai-query` 路由 + `deploy/apisix/config.yaml` 插件白名单（`serverless-post-function`）；
- K8s：`deploy/k8s/50-edge/apisix-routes.yaml` 的 `ai-query`（`ai-query-api`）路由 + `apisix-helm-values.yaml` 插件白名单；
- 安全边界：`serverless-post-function` 仅允许由 Admin API/CRD 配置（公网 admin 仍 403），启用后在审核路由变更时需重点检查 Lua 内容；仅对 AI 路由启用，不影响其他路由。

验证：
```bash
# 伪造 X-User-Id 不应生效（ai-query 侧观察配额键 = token uid）
curl -s -X POST https://api.hqpush.example.com/api/v1/ai/parse \
  -H "Authorization: Bearer <access_token>" -H "X-User-Id: 00000000-0000-0000-0000-000000000000" \
  -H 'content-type: application/json' -d '{"text":"test"}'
# 无/非法 token 应由 jwt-auth 返回 401，且不会转发到上游
curl -s -o /dev/null -w '%{http_code}\n' -X POST https://api.hqpush.example.com/api/v1/ai/parse -H 'X-User-Id: forged'
```

## 6. 密钥轮换宽限（JWT/内部令牌，配合 `docs/ops/secrets-rotation.md`）

详见 `docs/ops/secrets-rotation-gateway.md`：biz-service 以 JWT `kid` 密钥环先切双钥；APISIX `jwt-auth` consumer 目前为单 `secret`（每 consumer 一个密钥），网关在滚动窗口同步切到新 `secret`，旧 access token 在 ≤2h TTL 内首次 401 后由匿名 `/api/v1/auth/refresh` 换取新签 token 自愈；轮换窗口需监控 401 率并避免与发版/维护窗口叠加。`X-Internal-Token` 双令牌由 biz-service 接受新旧，网关侧 `/api/v1/admin/*` 仍 403，不受影响。

## 7. 边缘与运行时协同配置（runtime/ci 对齐项）

来自 runtime #61 / `docs/ops/ws-gateway-capacity.md` / `docs/ops/observability-and-ai-quota.md` 的部署侧要求，已在 `deploy/k8s/20-workloads/` 落地：

1. **WS 网关超时协同（已满足）**：standalone `ws-gateway` upstream 与 K8s `ApisixUpstream/ws-gateway` 的 `read/send=3600s`，大于 `WS_GATEWAY_PING_INTERVAL=30s` 与 `READ_TIMEOUT=90s`；若运行时调大 `PING_INTERVAL`/`READ_TIMEOUT`，需同步调大 `deploy/apisix/apisix.yaml` 与 `deploy/k8s/50-edge/apisix-upstreams.yaml` 的 ws upstream 超时，并保证负载均衡/SLB idle timeout 也大于 ping 周期；
2. **`HQ_TRUSTED_PROXIES`（ai-query，base 安全默认 + staging/prod overlay 覆盖）**：base `20-workloads/ns-ai.yaml` 为最小安全默认 `127.0.0.1,::1`（`dev-desktop` 继承回环）；`overlays/staging` 与 `overlays/prod` 通过 `patch-ai-trusted-proxies.yaml` 覆盖为 `10.20.0.0/16,127.0.0.1,::1`（`10.20.0.0/16` 与 `infra/terraform` 默认 `vpc_cidr` 占位对齐，覆盖 Pod 网段/APISIX 来源 + loopback）；**若实际集群 Pod CIDR 不同，必须在 overlay 中改为实际 CIDR**，禁止 `0.0.0.0/0`（否则直连客户端可伪造 XFF/X-User-Id）。runtime `ai-query` 默认仅信任 loopback，K8s 集群内 APISIX 来源为 Pod IP；验证：直连 ai-query Pod（非网关来源）伪造 `X-User-Id` 不应产生 `llm:quota:user:*`，经 APISIX 带合法 access token 应产生该 key（runtime 文档 §验证清单）；
3. **OTel 端点/服务名注入（已配置于 6 个 Go Deployment + ai-query）**：`20-workloads` 的 hq-gateway / quote-push / ws-gateway / notify / ingest-worker / outbox-publisher 均注入 `OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.ns-infra.svc:4317`、`OTEL_EXPORTER_OTLP_PROTOCOL=grpc`、`OTEL_SERVICE_NAME=<服务名>`（K8s Collector Service `otel-collector.ns-infra.svc:4317`，见 `40-stateful/otel-tempo.yaml`；ns-infra NetworkPolicy 已放行 app namespace 入站）。未注入时服务保持 trace_id/traceparent 日志与头透传，仅不上报 OTLP span。本机 Compose/宿主机进程运行时需自行 export 同等环境变量（Compose 仅编排 Flink/观测组件，Go 服务为宿主机进程，属 obs/本地运行配置）；
4. **ws-gateway 连接上限/keepalive/drain（已配置于 `ns-push` Deployment env）**：`WS_GATEWAY_MAX_CONNS=50000`（按现有 2Gi 内存 limit × 15~25KB/连接 预算；HPA 连接阈值 20000 应低于该值）、`WS_GATEWAY_PING_INTERVAL=30s`、`WS_GATEWAY_READ_TIMEOUT=90s`、`WS_GATEWAY_DRAIN_GRACE=10s`；沿用 `terminationGracePeriodSeconds: 60`（>= DRAIN_GRACE+5s）与 preStop。HPA `scaleDown stabilizationWindowSeconds=300` 保留；
5. **节点 nofile/sysctl（节点级，需运维/节点 bootstrap 下发）**：按 `docs/ops/ws-gateway-capacity.md §2`：
   - 容器/进程 `nofile >= 2*MAX_CONNS + 65536`：`MAX_CONNS=50000` 时最低 `165536`，建议 `262144`（若上调回 200000 则需 `524288`）；K8s 通过 containerd `default_ulimits`（`/etc/containerd/config.toml` 或节点 systemd `LimitNOFILE`）下发，无法在 Pod spec 直接声明；
   - 节点 `fs.file-max >= 2 * (副本数 * MAX_CONNS) + 65536`（例 16 副本×50000 → `1665536`，建议 `2097152`）；
   - 推荐节点 `sysctl`：`net.core.somaxconn=65535`、`net.ipv4.tcp_max_syn_backlog=65535`、`net.ipv4.ip_local_port_range=10240 65535`、`net.ipv4.tcp_tw_reuse=1`、`net.ipv4.tcp_fin_timeout=15`、`net.core.rmem_max=16777216`、`net.core.wmem_max=16777216`、`net.ipv4.tcp_rmem=4096 87380 16777216`、`net.ipv4.tcp_wmem=4096 65536 16777216`（保留 `net.ipv4.tcp_syncookies=1`；勿用已移除的 `tcp_tw_recycle`）；
   - 上线前检查：`cat /proc/<pid>/limits | grep -i open`、`ss -s`、`ss -tan state established | wc -l`。

## 8. RUM 匿名上报路由（obs #92/#93 / docs/ops/rum.md）

- **路由**：精确路径 `/api/v1/rum`（避免被 `/api/*` 的 jwt-auth 拦截）→ 前端 RUM 采集服务：
  - standalone：`deploy/apisix/apisix.yaml` 中 `rum-collector` 路由，upstream `host.docker.internal:23043`（compose `rum-collector` 服务映射 23043）；
  - K8s：`deploy/k8s/50-edge/apisix-routes.yaml` 中 `ns-infra/rum-collector` ApisixRoute → Service `rum-collector:23043`；`apisix-upstreams.yaml` 配 `/healthz` 健康检查/短超时/`retries:1`。
- **鉴权**：不挂 `jwt-auth`（登录页/未登录也能上报）；`OPTIONS` 预检透传到 rum-collector，由服务自身返回 CORS 头（插件白名单不含 `cors`）；`limit-count` 共享 Redis 计数 120/min/IP 防刷；
- **边界**：仅匹配精确 `/api/v1/rum`（POST/OPTIONS 由服务校验，非 POST 返回 405）；`/api/v1/admin/*` 与 `/internal/*` 403 阻断保持不变；`rum-collector` 仅暴露在集群内部，公网只经该路由进入；
- **验证**：
  ```bash
  # 预检应 204 且带 Access-Control-Allow-Origin
  curl -s -i -X OPTIONS https://api.hqpush.example.com/api/v1/rum -H 'Origin: https://app.example.com' -H 'Access-Control-Request-Method: POST' | head -12
  # 上报应 204（无 token）
  curl -s -o /dev/null -w '%{http_code}\n' -X POST https://api.hqpush.example.com/api/v1/rum \
    -H 'content-type: application/json' -H 'Origin: https://app.example.com' \
    -d '{"type":"page_load","app":"pc","page":"/","duration_ms":120}'
  ```
- **配置**：`RUM_ALLOWED_ORIGINS` 在 `deploy/k8s/40-stateful/observability-rum-collector.yaml` ConfigMap（生产替换为真实 pc/h5 域名，禁止 `*`）；
- 集成说明：`rum-collector` 的 Deployment/Service/ConfigMap 由 obs 分支提供，已由 integrator 合入 40-stateful；本路由与 upstream 清单在 50-edge/apisix 范围内。

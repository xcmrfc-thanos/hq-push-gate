# APISIX 网关加固配置（docs/13 一「API 网关」）

## 1. 改造内容

| 能力 | standalone `deploy/apisix/apisix.yaml` | K8s `deploy/k8s/50-edge/` | 说明 |
|---|---|---|---|
| 上游健康检查 | 每个业务 route 的 `upstream.checks`（active HTTP `/healthz` + passive） | `apisix-upstreams.yaml` 中每服务 `ApisixUpstream.healthCheck` | 健康检查失败节点自动摘除；`/healthz` 覆盖全部服务（含 web/status-page） |
| 超时 | `upstream.timeout` `connect/send/read`（AI read 90s、WS 3600s） | `ApisixUpstream.timeout` 同口径 | 防止慢上游耗尽网关连接；WS 长连接不沿用短读超时 |
| 重试 | `upstream.retries` + `retry_timeout` | `ApisixUpstream.retries` | 仅对幂等/安全路由开启 `retries: 1`；`auth-public`/`open-api`/`ai-query`/`ws`/`notify hooks` 显式 `retries: 0`（避免重复登录计数、AK/SK nonce 重放、LLM 重复计费、回调重复处理、WS 握手重复） |
| 多副本限流 | `limit-count.policy: redis`（`redis_host: redis`） | `limit-count.config.policy: redis`（`redis_host: redis-hq-master.ns-infra.svc`） | 共享计数：多副本额度不再随副本数线性放大；`allow_degradation: true` 保证 Redis 短暂故障时降级放行而非全站 503 |
| 保留语义 | `/api/v1/admin/*` 显式 403、`/internal/*` 显式 403、JWT、AK/SK、WS 路由不变 | 同步保留 | 改动仅追加 upstream 配置与限流策略 |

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

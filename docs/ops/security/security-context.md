# 工作负载安全上下文、资源边界与管理面 RBAC

> 覆盖 K8s Pod/容器 `securityContext`、成本与一致标签、`ResourceQuota`/`LimitRange`、`check-k8s-hardening.py` 校验以及 `/api/v1/admin/**` RBAC 审计模型。

## 1. Pod / 容器 `securityContext`

业务工作负载（`deploy/k8s/20-workloads/*.yaml`）统一配置非 root、只读根文件系统、丢弃全部 Linux capability 与 `RuntimeDefault` seccomp：

```yaml
# Pod 级
securityContext:
  runAsNonRoot: true
  runAsUser: 10001
  runAsGroup: 10001
  fsGroup: 10001
  seccompProfile:
    type: RuntimeDefault
# 容器级
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
```

| 工作负载 | 命名空间 | 运行 UID | 可写临时目录 |
|---|---|---|---|
| `hq-gateway`（含内置 RUM） / `market-worker` | `ns-realtime` | `10001` | `/tmp` emptyDir |
| `ws-gateway` / `notify`（含内置 Outbox） | `ns-push` | `10001` | `/tmp` emptyDir |
| `biz-service` | `ns-query` | `10001`（`-XX:MaxRAMPercentage=65.0`，上限 `1536Mi`） | `/tmp` emptyDir |
| `ai-query` | `ns-ai` | `10001`（`PYTHONDONTWRITEBYTECODE=1`，HPA `2..8`，上限 `512Mi`） | `/tmp` emptyDir |
| `30-jobs` 离线 CronJob（`sync-symbol-meta` / `kline-reconcile` / `compute-daily-indicators` / `sync-announcements` / `compute-daily-scores`） | `ns-offline` | `10001` | `/tmp` emptyDir |
| `web` | `ns-web` | `10001` | `/data`、`/config`、`/tmp` emptyDir |

全部 Deployment 统一配置 `revisionHistoryLimit: 5`、`progressDeadlineSeconds: 300`、`minReadySeconds: 5` 与 `imagePullPolicy: IfNotPresent`。

## 2. 一致标签与成本标签

- **基础标签**：`app`、`app.kubernetes.io/name`、`app.kubernetes.io/component`、`app.kubernetes.io/part-of: hq-push-gate`、`app.kubernetes.io/managed-by: kustomize`、`team: platform`。
- **命名空间标签**（`deploy/k8s/00-platform/ns-quota.yaml`）：`team: platform`、`hq-tier: app|infra|edge`（`NetworkPolicy` 基于 `hq-tier: edge` 放行网关至 `ns-infra` Redis/RUM 与 `ns-query` `biz-service`）。
- **配额基线**：`ns-push`（`requests 20C/20Gi`、`limits 36C/36Gi`）、`ns-query`（`requests 8C/8Gi`、`limits 10C/10Gi`）、`ns-ai` 支持 `ai-query` HPA `2..8` 副本。
- **环境成本标签**（`deploy/k8s/overlays/{dev-desktop,staging,prod}/kustomization.yaml`）：`includeSelectors: false` + `includeTemplates: true` 注入 `environment: dev|staging|prod`、`hq-env`、`team: platform`。

## 3. 资源边界与静态门禁

- `deploy/k8s/00-platform/ns-quota.yaml` 与 `deploy/k8s/00-platform/limitranges.yaml` 为 6 个业务命名空间配置 `ResourceQuota` 与 `LimitRange`。
- `scripts/security/check-k8s-hardening.py` 校验工作负载、Job、Stateful、本地观测与 `status-page` 的安全上下文、资源边界与 `secretKeyRef` 引用一致性。

```bash
python3 scripts/security/check-k8s-hardening.py
kubectl kustomize deploy/k8s/00-platform >/dev/null
kubectl kustomize deploy/k8s/20-workloads >/dev/null
```

## 4. 运行时注入协同

- **`ai-query`**：`HQ_TRUSTED_PROXIES` base 默认 `127.0.0.1,::1`；`overlays/{staging,prod}` 经 `patch-ai-trusted-proxies.yaml` 覆盖为集群实际 Pod CIDR + loopback（禁止 `0.0.0.0/0`），见 [anti-abuse.md](anti-abuse.md)。
- **OTel 端点**：业务服务通过 `OTEL_EXPORTER_OTLP_ENDPOINT` 与 `OTEL_SERVICE_NAME` 导出 W3C `traceparent` 链路，见 [observability.md](../observability/observability.md)。
- **`ws-gateway`**：连接上限与优雅排空配置见 [ws-capacity.md](../deploy/ws-capacity.md)。

## 5. 运维管理面 RBAC 与审计（`biz-service`）

适用范围：`biz-service` 暴露的 `/api/v1/admin/**`（公网仍由 APISIX 显式返回 403，构成双层防线）。

| 凭据 | 条件 | 结果 | 审计操作人 |
|---|---|---|---|
| `Authorization: Bearer <access JWT>` | JWT 有效（`typ=access`）、`user.status=1`、`user.role=ADMIN` | 允许 | `user.username` |
| `Authorization: Bearer <access JWT>` | JWT 有效但 `role != ADMIN` | 403 `40300` | — |
| `X-Internal-Token: <token>` | 恒时比较匹配 `HQ_INTERNAL_TOKEN`（兼容 `HQ_INTERNAL_TOKEN_PREVIOUS` 灰度期） | 允许 | `internal-token` |
| 缺失 / 无效 | — | 401（JWT `40101` / 内部令牌 `40103`） | — |

管理端写操作全部记录 `admin_audit_log(operator, action, target_type, target_id, detail)`，`operator` 仅取自已认证主体，**忽略请求体中的 `operator` 字段**。覆盖动作包括：`grant_plan`、`bench_tick_source`、`bench_create_users`、`bench_create_rules`、`backfill_plaintext_secrets` 以及用户启用/禁用治理。

```sql
-- 查看与提升管理员账号（受控通道执行；注册接口仅允许创建 USER）
SELECT id, username, role, status FROM "user" WHERE role = 'ADMIN';
UPDATE "user" SET role = 'ADMIN' WHERE username = 'alice';
```

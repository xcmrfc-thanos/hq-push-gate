# 状态页与维护模式

## 1. 组成

| 组件 | 位置 | 说明 |
|---|---|---|
| 静态状态页/维护页 | `deploy/status-page/index.html`、`maintenance.html`、`Caddyfile`、`Dockerfile` | 独立 Caddy 镜像，无外部依赖；页面读取 `flags/maintenance` 与 `flags/message` |
| 镜像 | `ghcr.io/hqpush/status-page:1.0.0` | 构建：`docker build -f deploy/status-page/Dockerfile -t ghcr.io/hqpush/status-page:1.0.0 .` |
| K8s 工作负载 | `deploy/k8s/50-edge/status-page.yaml`（ns-web） | 2 副本 Deployment + Service + PDB + ConfigMap `maintenance-mode`（`maintenance`/`message`） |
| APISIX 路由（K8s） | `deploy/k8s/50-edge/routes/ws-hooks-web.yaml` 中 `status-page` | `/status` 与 `/status/*` 匿名转发到 `status-page:8080` |
| APISIX 路由（单机） | `deploy/apisix/apisix.yaml` 中 `status-page-root` / `status-page` | upstream `host.docker.internal:23040`，本地运行状态页容器映射 23040 |
| 维护跳转路由 | `deploy/k8s/50-edge/maintenance-route.yaml`（默认不纳入 kustomize） | `redirect` 插件把 `/*` 302 到 `/status/maintenance.html` |
| 开关脚本 | `deploy/status-page/toggle-maintenance.sh` | 一键切换 ConfigMap 公告 + apply/delete 维护路由 |

`/status` 与 `/status/*` 在 APISIX radixtree 中比 `/*` 更深，维护路由开启时仍优先命中状态页/维护页，保证公告页始终可访问。

## 2. 维护模式开关

### K8s（推荐）
```bash
# 开启：公告 + 公网其余路径 302 到维护页
deploy/status-page/toggle-maintenance.sh --on --message "系统升级维护中，预计 30 分钟恢复"

# 查看当前公告与路由状态
deploy/status-page/toggle-maintenance.sh --status

# 关闭：恢复正常路由并更新状态页公告
deploy/status-page/toggle-maintenance.sh --off
```
可用环境变量：`NAMESPACE`（默认 `ns-web`）、`KUBECTL`、`ROUTE_FILE`（默认 `deploy/k8s/50-edge/maintenance-route.yaml`）；加 `--dry-run` 只打印命令。

前置：APISIX 插件白名单已含 `redirect`（`deploy/apisix/config.yaml` 与 `deploy/k8s/50-edge/apisix-helm-values.yaml` 已同步）；`maintenance-route.yaml` 所在命名空间（`ns-web`）与 status-page Service 一致。

等价手工操作：
```bash
kubectl -n ns-web patch configmap maintenance-mode --type merge \
  -p '{"data":{"maintenance":"true","message":"系统维护中，请稍后重试。"}}'
kubectl apply -f deploy/k8s/50-edge/maintenance-route.yaml
# 关闭
kubectl -n ns-web delete apisixroute maintenance-redirect --ignore-not-found
kubectl -n ns-web patch configmap maintenance-mode --type merge \
  -p '{"data":{"maintenance":"false","message":"所有系统运行正常。"}}'
```

### 单机开发（Compose / standalone APISIX）
1. 启动状态页（优先使用内置 `status` profile）：
   ```bash
   docker compose -f deploy/docker-compose.yml --profile status up -d status-page
   # 映射 127.0.0.1:23040 -> 8080；也可手工构建：
   # docker build -f deploy/status-page/Dockerfile -t hqpush/status-page:1.0.0 . && docker run --rm -p 23040:8080 hqpush/status-page:1.0.0
   ```
2. 维护时把 `deploy/apisix/maintenance-route.example.yaml` 的路由合并进 `deploy/apisix/apisix.yaml` 的 `routes` 并重启 apisix 容器；结束时移除该路由并重启。

## 3. 验证

```bash
# K8s
kubectl -n ns-web get deploy,svc,pdb,configmap maintenance-mode
kubectl -n ns-web get apisixroute status-page maintenance-redirect -o wide
curl -sI https://hqpush.example.com/status/ | head -5
curl -s  https://hqpush.example.com/status/flags/maintenance
# 维护开启后：业务路径应 302 到 /status/maintenance.html，状态页仍 200
curl -sI https://api.hqpush.example.com/api/v1/auth/login | grep -iE 'HTTP/|location'
```

本地静态校验：
```bash
bash -n deploy/status-page/toggle-maintenance.sh
python3 -c "import yaml; list(yaml.safe_load_all(open('deploy/k8s/50-edge/status-page.yaml')))"
```

## 4. 与告警/应急的联动
- 计划内维护：先发布公告（`toggle-maintenance.sh --on`）并通知值班/客服，再执行变更；变更窗口结束立即 `--off` 并核验业务路径 200；
- 非计划故障：若主链路短时间无法恢复，可先开维护模式避免用户看到大量 5xx（同时保留状态页说明进展）；具体止损判定见 obs 值班/止损文档；
- 维护期间 Prometheus 对业务端点的拨测告警应先静默（Alertmanager silence），避免告警风暴；恢复后确认无遗留 silence。

## 5. 待外部环境落实
- 公网域名/入口与 TLS 证书接线（`status-page` 镜像已纳入 `.github/workflows/release.yml` 11 镜像发布矩阵）；
- 若需多地域状态页/历史事件记录，需接入外部状态页服务或持久化存储（当前为静态公告 + 配置开关）。

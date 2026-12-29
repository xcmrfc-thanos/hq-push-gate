# 外部拨测（blackbox-exporter）与多地域探针

> 目标：从用户视角/多地域验证公网登录页、登录 API、行情 API 与 WS 入口可达性，
> 弥补进程内 `/healthz` 只能反映单实例存活的盲区。

## 1. 组件与拓扑

```text
多地域 Prometheus/探测源 ── /probe?target=<URL>&module=<m> ──> blackbox-exporter :9115
                                                               │
                                                               └─ 探测公网入口（APISIX :443 / 开发 :23010）
                                                                  login / quote / ws
```

| 组件 | Compose（`--profile edge,obs`） | K8s（`ns-infra`） | 配置 |
|---|---|---|---|
| blackbox-exporter | `23039 -> 9115` | `deployment/blackbox-exporter`，Service `:9115` | `deploy/observability/blackbox/blackbox.yml`、`deploy/k8s/40-stateful/observability-blackbox.yaml` |
| Prometheus job | `blackbox-http`（file_sd） | 外部/Operator 按相同 relabel 配置抓取 Service `blackbox-exporter:9115` | `deploy/observability/prometheus.yml` |
| 探测目标 | `deploy/observability/blackbox/targets.yml` | ConfigMap `blackbox-targets`（集群内 DNS 冒烟） | `deploy/observability/blackbox/targets*.yml*` |
| 告警规则 | `hq-probes` 组 | `deploy/observability/prometheus/rules/edge-and-availability.yml` | `ProbeFailing` / `ProbeFailingCritical` / `ProbeLatencyHigh` / `ProbeTLSExpiringSoon` |

## 2. 探测模块

`deploy/observability/blackbox/blackbox.yml` 定义：

| module | 目标 | 期望状态码 | 说明 |
|---|---|---|---|
| `http_2xx` | 登录/首页 | 2xx | 验证 Web 静态资源与 TLS |
| `http_login_post` | `/api/v1/auth/login` | 200/400/401/429 | POST 占位凭据，验证网关+认证链路（429 视为限流生效） |
| `http_api_probe` | `/api/v1/quote/snapshot?...` | 200/401/403/429 | 匿名探测受保护接口；401/403 证明路由与鉴权链路在线 |
| `ws_gateway` | `/ws` | 101/400/401/403/426 | 带 WS Upgrade 头，验证 WS 路由/网关；5xx 或连接失败才算失败 |
| `tcp_connect` | `host:port` | TCP 建连成功 | 自定义端口/TLS 端口可达性 |

> 生产如提供只读探测 token，可把 `http_api_probe` 的 `valid_status_codes` 收敛为 `[200]`
> 并在模块中加 `Authorization: Bearer <probe-token>`（token 由 Secret/环境注入，不入库）。

## 3. Compose 使用

```bash
# 需要 APISIX+web（edge profile）提供 23010 入口
docker compose -f deploy/docker-compose.yml --profile edge,obs up -d
# 手动验证一次探测
curl -fsS "http://127.0.0.1:23039/probe?module=http_2xx&target=http://host.docker.internal:23010/" \
  | grep -E "^probe_success|^probe_duration_seconds"
# Prometheus targets 页面确认 job=blackbox-http 在线
open http://127.0.0.1:23007/targets
```

Prometheus 通过 `file_sd_configs` 读取 `/etc/prometheus/probes/targets.yml`（Compose 挂载
`deploy/observability/blackbox/targets.yml`），每项标签 `module/probe/region/env` 决定模块和告警维度。
relabel 规则把目标 URL 写入 `__param_target`、把 `module` 写入 `__param_module`，并把真正抓取地址
重写为 `blackbox-exporter:9115`（生产替换为 blackbox Service 地址或各地域 blackbox 地址）。

## 4. 多地域/生产目标（env 占位符）

仓库默认只提供开发目标 `deploy/observability/blackbox/targets.yml`。生产/多地域使用模板
`deploy/observability/blackbox/targets.prod.yml.example`，通过环境变量渲染目标文件：

```bash
export PROBE_BASE_CN_EAST="https://api.example.com"
export PROBE_BASE_CN_NORTH="https://api-bj.example.com"
export PROBE_BASE_SG="https://api-sg.example.com"
export PROBE_QUOTE_QUERY="market=A_SHARE&symbols=600519"
envsubst < deploy/observability/blackbox/targets.prod.yml.example > /etc/prometheus/probes/targets.yml
```

模板为每个地域生成 4 条探测（`web-login`、`auth-login`、`quote-api`、`ws-endpoint`），
标签 `region` 区分华东/华北/海外。多地域部署方式二选一（都由基础设施侧落地）：

1. **各地域独立探测源**：每个地域部署一套 Prometheus + blackbox-exporter，抓取本地 blackbox
   探测本地公网入口，中心 Alertmanager 通过 `region` 标签汇聚；避免单点探测源误判。
2. **中心 Prometheus + 多地域 blackbox**：Prometheus 配置多个 `blackbox-http-<region>` job
   （或 file_sd 按 region 分组），分别把 `__address__` 重写到各地域 blackbox-exporter 地址。

K8s 部署：

```bash
kubectl apply -k deploy/k8s/40-stateful
kubectl -n ns-infra port-forward svc/blackbox-exporter 9115:9115
# 用集群内目标验证（ConfigMap blackbox-targets 提供，可被 Prometheus 挂载）
curl -fsS "http://127.0.0.1:9115/probe?module=http_2xx&target=http://web.ns-web.svc.cluster.local:8080/"
```

生产 Prometheus（Operator/Helm）抓取配置参考：

```yaml
- job_name: blackbox-http
  metrics_path: /probe
  file_sd_configs:
    - files: ["/etc/prometheus/probes/targets.yml"] # 由 ConfigMap/Secret 挂载或流水线渲染
      refresh_interval: 1m
  relabel_configs:
    - source_labels: [__address__]
      target_label: __param_target
    - source_labels: [module]
      target_label: __param_module
    - source_labels: [__param_target]
      target_label: instance
    - target_label: __address__
      replacement: blackbox-exporter.ns-infra.svc.cluster.local:9115
```

## 5. 告警规则与指标

| 指标 | 来源 | 用途 |
|---|---|---|
| `probe_success` | blackbox-exporter | 0 表示探测失败 |
| `probe_duration_seconds` | blackbox-exporter | 探测总耗时（s） |
| `probe_http_status_code` | blackbox-exporter | 实际 HTTP 状态码（排障） |
| `probe_ssl_earliest_cert_expiry` | blackbox-exporter | 证书最早到期 Unix 时间戳（外部视角） |

`hq-probes` 告警：

- `ProbeFailing`（warning，2m）：任一目标 `probe_success == 0`；
- `ProbeFailingCritical`（critical，5m）：持续失败；
- `ProbeLatencyHigh`（warning，5m）：`probe_duration_seconds > 2`；
- `ProbeTLSExpiringSoon`（warning，1h）：外部证书 14 天内到期（与 cert-manager 内部告警互补）。

## 6. 排障

- `probe_success=0` 且 `probe_http_status_code=0`：DNS/TCP/TLS 连接失败或超时；确认 blackbox
  容器网络、安全组与公网 DNS。Compose 下确认 blackbox 容器有 `host.docker.internal` 解析
  （已配置 `extra_hosts`）且 APISIX 已启动。
- 状态码不符：根据 `module` 的 `valid_status_codes` 调整（例如新增登录限流状态码 429）。
- 429 持续出现：公共探测 IP 触发限流，考虑为探测源设置白名单或降低探测频率（`scrape_interval`/job 覆盖）。
- K8s 内探测公网域名失败：确认 CoreDNS/NetworkPolicy 允许 `ns-infra` 出网。

## 7. 外部依赖/上线前待办

- 真实生产域名、多地域探测节点与 DNS 记录（仓库只提供占位符与渲染方式）。
- 若探测受保护 API 需要只读 token，由部署流水线注入 Secret（不入库）。
- 生产 Prometheus 抓取 `blackbox-exporter`（含 `prometheus.io/scrape` 注解或 ServiceMonitor）需在集群观测栈中接线。

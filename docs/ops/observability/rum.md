# 前端 RUM（真实用户监控）采集与接入

> 目标：采集页面加载、首屏/绘制耗时、JS 报错、
> 未处理 Promise rejection 与 API 失败，落 Prometheus 指标并配置告警。

## 1. 组成

| 组件 | 位置 | 说明 |
|---|---|---|
| RUM 采集服务 | `services/rum-collector/` | Go 零依赖 HTTP 服务：`POST /api/v1/rum`、`/healthz`、`/readyz`、`/metrics`，默认端口 `23043` |
| 前端埋点（PC） | `apps/pc-web/src/rum.ts` + `main.tsx` | 默认 no-op，仅在 `VITE_RUM_ENDPOINT` 非空时启用 |
| 前端埋点（H5） | `apps/h5/src/rum.ts` + `main.tsx` | 同上，`app=h5` |
| Compose | `deploy/docker-compose.yml` 的 `rum-collector`（`--profile obs`） | 端口 `23043`，Prometheus job `rum-collector` 抓取 |
| K8s | `deploy/k8s/40-stateful/observability-rum-collector.yaml` | `ns-infra` Deployment ×2 + Service + PDB + ConfigMap |
| 告警 | `deploy/observability/prometheus/rules/edge-and-availability.yml` 的 `hq-rum` 组 | API 失败占比、JS 报错速率、FCP P75 |
| 指标缺口/路由 | 见 §6 | APISIX 匿名路由 `/api/v1/rum` 由 infra/integrator 接线 |

## 2. 前端启用方式

环境变量（构建期注入，Vite `import.meta.env`）：

| 变量 | 说明 | 示例 |
|---|---|---|
| `VITE_RUM_ENDPOINT` | RUM 上报 URL；**为空则完全 no-op**（不注册监听、不 patch fetch） | 生产同源 `/api/v1/rum`；本地直连 `http://localhost:23043/api/v1/rum` |
| `RUM_ALLOWED_ORIGINS`（服务端） | 采集服务允许的浏览器 Origin，逗号分隔；默认 `*`（仅开发） | `https://app.example.com,https://m.example.com` |

构建示例：

```bash
# 生产同源（经 APISIX /api/v1/rum 转发到 rum-collector）
VITE_RUM_ENDPOINT=/api/v1/rum npm run build:pc
VITE_RUM_ENDPOINT=/api/v1/rum npm run build:h5
```

> 本地 dev 注意：`apps/*/vite.config.ts` 当前把 `/api` 代理到 `biz-service:23026`，
> 未单独代理 `/api/v1/rum`。因此本地联调请把 `VITE_RUM_ENDPOINT` 设为绝对地址
> `http://localhost:23043/api/v1/rum`，并让服务端允许 dev origin：
> ```bash
> RUM_ALLOWED_ORIGINS=http://localhost:23031,http://localhost:23032 \
>   go run ./services/rum-collector/cmd/rum-collector
> # 或（obs profile）
> docker compose -f deploy/docker-compose.yml --profile obs up -d --build rum-collector
> ```
> 若希望 dev 走同源相对路径，需由 integrator 在 vite 配置的 `/api` 之前增加
> `/api/v1/rum -> http://localhost:23043` 代理（不在本次改动范围）。

## 3. 上报事件契约（POST /api/v1/rum）

单条 JSON（也兼容 `navigator.sendBeacon` 的 `Blob application/json`），成功返回 `204 No Content`；
错误返回 `{code,msg}`：`400` 非法 JSON/字段、`403` Origin 不允许、`405` 方法不允许、`413` 超过
`RUM_MAX_BODY_BYTES`（默认 32KB）。

| 字段 | 类型 | 适用 type | 说明 |
|---|---|---|---|
| `app` | string | 全部 | `pc-web` / `pc` / `h5` / `admin`（服务端白名单，其他值统一回落 `other`，防止公共端点高基数标签 DoS） |
| `type` | string | 全部 | `page_load` / `first_screen` / `js_error` / `unhandledrejection` / `api_failure` |
| `ts` | number | 全部 | 客户端时间戳（ms），服务端仅接收不用于计算 |
| `path` | string | 全部 | 当前页面 pathname（前端已剥离 query，≤256） |
| `metric` | string | `first_screen` | `fp` / `fcp` / `lcp` / `dom_content_loaded` / `first_screen`（白名单外回落 `first_screen`） |
| `duration_ms` | number | `page_load` / `first_screen` | 耗时（ms，0~600000） |
| `message` | string | `js_error` / `unhandledrejection` | 错误信息（前端截断 500 字符） |
| `source` / `line` / `col` | string/number | `js_error` | 错误文件 pathname / 行 / 列 |
| `method` / `endpoint` / `status` / `status_class` | string/number | `api_failure` | HTTP 方法、请求 pathname、状态码；status<=0 记为 `network` |

CORS：`OPTIONS /api/v1/rum` 返回 204；`Origin` 命中允许列表时回写
`Access-Control-Allow-Origin`（或 `*`）与 `Vary: Origin`，否则 403。不带 `Origin` 的服务端调用放行。

前端采集点（`src/rum.ts`）：

- `page_load`：`load` 事件完成（优先 `PerformanceNavigationTiming.loadEventEnd`，兜底 `performance.now()`）；
- `first_screen`：`PerformanceObserver` 观察 `paint`（`first-paint` → fp、`first-contentful-paint` → fcp）、
  `largest-contentful-paint`（lcp，在 pagehide/visibility hidden 冲刷）以及 `DOMContentLoaded` 兜底；
- `js_error`：`window.addEventListener("error")`；
- `unhandledrejection`：`window.addEventListener("unhandledrejection")`；
- `api_failure`：包装 `window.fetch`，HTTP `>=400` 或网络异常上报（`AbortError` 忽略；RUM 自身请求跳过避免递归）。

## 4. Prometheus 指标

| 指标 | 类型 | 标签 | 含义 |
|---|---|---|---|
| `rum_page_loads_total` | counter | `app` | 页面加载完成次数 |
| `rum_page_load_seconds` | histogram | `app` | 页面加载耗时（秒） |
| `rum_first_screen_seconds` | histogram | `app`, `metric` | 首屏/绘制里程碑耗时（秒） |
| `rum_js_errors_total` | counter | `app`, `kind`(`js_error`/`unhandledrejection`) | JS 错误数 |
| `rum_api_failures_total` | counter | `app`, `status_class`(`2xx/3xx/4xx/5xx/network/timeout/other`) | API 失败数 |
| `rum_events_total` | counter | `app`, `type` | 接收事件总数（用于计算失败占比） |
| `rum_events_rejected_total` | counter | `reason` | 拒绝事件数（排障/防滥用） |

PromQL 示例：

```promql
# 近 10 分钟前端 API 失败占比
sum(rate(rum_api_failures_total[10m])) / clamp_min(sum(rate(rum_events_total[10m])), 0.001)

# 各 app FCP P75（秒）
histogram_quantile(0.75, sum by (le, app) (rate(rum_first_screen_seconds_bucket{metric="fcp"}[15m])))

# PC 端未处理 rejection 速率
sum by (kind) (rate(rum_js_errors_total{app="pc-web"}[5m]))
```

`hq-rum` 告警（`deploy/observability/prometheus/rules/edge-and-availability.yml`）：

- `RumApiFailureRateHigh`（warning，10m）：API 失败事件 / 总事件 > 10%；
- `RumJsErrorSurge`（warning，5m）：JS 错误速率 > 0.5/s；
- `RumFirstScreenSlow`（warning，15m）：FCP P75 > 3s；
- 采集服务自身不可抓取由 `ObservabilityComponentDown{job="rum-collector"}` 覆盖。

## 5. Prometheus 抓取与部署

- Compose：`deploy/observability/prometheus.yml` 已加 job `rum-collector`，目标 `host.docker.internal:23043`；
  `rum-collector` 服务在 `--profile obs` 中映射 `23043:23043`。
- K8s：Pod 注解 `prometheus.io/scrape=true`、`prometheus.io/port=23043`、`prometheus.io/path=/metrics`；
  Prometheus Operator 可用 ServiceMonitor 选择 `ns-infra/rum-collector` Service 的 `http` 端口。
- 健康检查：`GET /healthz`（存活）、`GET /readyz`（就绪，始终 200）、`GET /metrics`。

## 6. 需要 integrator/infra 接线的公网路由（APISIX 为 infra 所有）

浏览器同源上报 `/api/v1/rum` 时，APISIX 必须新增一条**匿名可达**的精确路由（优先于 `/api/*`，
不能挂 jwt-auth，否则未登录/登录页 RUM 无法上报；限流防刷）：

```yaml
# deploy/apisix/apisix.yaml（standalone）或 ApisixRoute；语义与 auth-public 相同
- uri: /api/v1/rum
  name: rum-collector
  upstream:
    nodes:
      "rum-collector.ns-infra.svc.cluster.local:23043": 1 # Compose 环境为 host.docker.internal:23043
    type: roundrobin
  plugins:
    limit-count:
      count: 120
      time_window: 60
      rejected_code: 429
      key: remote_addr
```

说明：CORS 由 rum-collector 自身返回响应头（APISIX 插件白名单当前不含 cors），APISIX 透传 `Origin`
请求头与响应头即可；OPTIONS 预检需一并路由到同一 upstream。

## 7. 验证

```bash
go test ./services/rum-collector/...
npm run typecheck --workspace apps/pc-web --workspace apps/h5
# 本地服务验证
go run ./services/rum-collector/cmd/rum-collector &
curl -fsS -X POST http://127.0.0.1:23043/api/v1/rum \
  -H 'Content-Type: application/json' \
  -d '{"app":"pc-web","type":"page_load","duration_ms":1200,"path":"/"}'
curl -fsS http://127.0.0.1:23043/metrics | grep '^rum_'
```

## 8. 已知边界/上线前待办

1. **APISIX `/api/v1/rum` 路由**与生产域名 Origin 配置由 infra/integrator 接线（§6）；
2. `deploy/k8s/overlays/prod/kustomization.yaml` 的 `images:` 需追加
   `ghcr.io/hqpush/rum-collector` 的不可变 release tag（本次改动范围仅 40-stateful）；
3. RUM 指标为客户端自报，存在被刷风险：生产建议在 APISIX 层加 IP/流量限流，必要时在前端加采样；
4. 不采集用户 ID/手机号/邮箱；`path` 仅 pathname，`message` 客户端截断 500 字符；如需更高保真再扩展字段并评审隐私。

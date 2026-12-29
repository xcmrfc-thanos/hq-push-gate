# web/ 前端独立 Monorepo（pc-web、h5、admin）

> 返回 [仓库总览](../README.md) ｜ [文档导航](../docs/README.md) ｜ 契约见 [03-data-and-contracts.md](../docs/architecture/03-data-and-contracts.md)

React 19 + Vite 8 + TypeScript 7（npm workspaces），Biome 2 + Vitest 5 门禁。采用 `app → features → shared` 分层、TanStack Query v5 管理服务端状态、`ky` 统一请求层、AntD 6 / AntD Mobile 5 + klinecharts 10。

| 应用 | 技术栈 | 页面 | 部署 |
|---|---|---|---|
| `pc-web/` | AntD 6 + klinecharts 10 | 登录/注册、行情（`/market`）、AI 选股（`/ai`：对话追问、过滤面板、四维客观评分与调权排序、动态指标列、CSV 导出）、Hooks 雷达（`/hooks`：策略雷达、多端点模板与投递回放）、K线（`/chart`：叠加均线/预警横线与四维评分卡片）、告警（`/alerts`）、规则（`/rules`）、个人中心（`/account`） | 镜像 `web`，根路径 `/` |
| `h5/` | AntD Mobile 5 | 登录、行情（`/quotes`：逐行 `useQuote` 记忆化）、轻量 K 线（`/quotes/kline`）、AI 选股（`/ai`：多轮对话、微盘摘要与四维评分）、规则（`/rules`）、告警（`/alerts`） | 镜像 `web`，子路径 `/h5/` |
| `admin/` | AntD 6 | 7 个懒加载 Tab（首包 `957 kB → 112 kB`）：渠道管理（`channels`）、LLM 渠道（`llm`）、Few-shot 样本（`fewshot`）、质量报表（`quality`）、套餐发放（`commerce`）、用户治理（`users`）、指标概览（`metrics`） | 仅内网使用，不进公网镜像 |

## 包分层

```text
packages/shared      契约类型、条件 schema v3 纯函数、精选模板、12 变量 Hook 模板预览、CSV 导出、格式化与涨跌色令牌
packages/api-client  ApiClient（ky：信封解析 + Bearer + 401 单飞换发）、QuoteSocket（WS 协议 + ws-ticket）
packages/web-core    会话 store、统一 watchlistStore（分组/自选共享）、TanStack Query 配置/查询键、实时数据层与错误文案
apps/*/src
  app/               路由清单（route-manifest）、守卫、布局、Provider、全局样式
  features/          按业务切片：<name>/{api,lib,model,ui}/ + index.ts（对外只经 index.ts）
  shared/            应用级单例（session/api/realtime/queryClient）与通用 UI
```

分层由 `web/biome.json` 的 `noRestrictedImports` 强制：`shared` 不得依赖 `features`/`app`，`features` 不得依赖 `app`，跨 `feature` 只能经 `@/features/<name>`，`packages` 不得依赖 app 内别名。

## 状态归属

- **服务端数据**（规则、策略雷达、Webhook 端点、AI 元数据、K 线历史、管理台列表）一律 TanStack Query；写操作用 `useInvalidatingMutation` 按查询键前缀失效。失败重试仅 5xx/网络 1 次，mutation 不重放。
- **会话**：`createSessionStore` 是 token 的唯一来源；`ApiClient` 与 `QuoteSocket` 均从此读取与写回。
- **实时数据**（行情、告警、连接状态）：`createRealtime` 的 zustand store，采用 `requestAnimationFrame` 批处理 `upsertQuotes`；行级组件通过 `useQuote(symbolKey)` 细粒度订阅与记忆化，避免高频 tick 触发父列表重渲染。
- **自选股与本地偏好**：`@hq/web-core` 统一暴露 `watchlistStore`（PC/H5 共享分组与自选），UI 主题偏好独立保存。

## 实时契约（见 [03-data-and-contracts.md](../docs/architecture/03-data-and-contracts.md)）

`QuoteSocket` + `createRealtime` 实现全部客户端约定：

- 30s `ping`/`pong` 心跳（回显 `client_ts` 计算 RTT）；断线 1s 起指数退避（上限 60s）+ 抖动；收到 `sys/drain` 立即重连到其它实例；
- 订阅按标的**引用计数**（多页面共享同一标的互不干扰），单例 `QuoteSocket` 统一管理 `channels` 与 `onKline` 闭合帧回调，接入 `sub_ack` 确认帧，重连后恢复全量订阅；
- 连上即 REST 校准快照（按 ts 取新，乱序无害）并按游标分页补拉未 ACK 告警；
- 告警按 `deliveryId` 去重（WS 推送与 REST 补拉共用去重集合）；
- **ACK = 送达回执**：收到即经 WS 回执，按上行帧上限的一半限速，避免告警突发触发服务端 20 帧/秒断连；
- 页面不可见时 `unsub` 全部行情、仅保留告警通道；恢复可见后重新订阅并校准快照；
- 登出断连并清空行情、告警、去重集合与查询缓存，避免跨账号串数据。

## 命令（在 `web/` 目录下执行，或从仓库根使用 `make web-*`）

```bash
cd web
npm ci                    # 安装前端 workspace 依赖
npm run dev:pc            # 23031（dev 代理：/api/v1/ai→ai-query:23041，/api→biz:23026，/ws→ws-gateway:23024；注：/api/v1/rum 与 /api/v1/scores 代理路径需按服务端 23021/23041 对齐）
npm run dev:h5            # 23032（同上）
npm run dev:admin         # 5175（/notify /ai /biz 直连内网服务，不经 APISIX）
npm run check             # Biome lint + format
npm run typecheck         # 三端 tsc --noEmit
npm test                  # Vitest（packages + apps/pc-web + apps/h5 + apps/admin）
npm run build             # 三端生产构建
cd .. && make web-image   # docker build -f deploy/docker/web.Dockerfile（pc + h5，Caddy 托管）
```

CI（`.github/workflows/ci.yml` 的 `web` job）依次执行 `check` → `typecheck` → `test` → `build`。

## 生产路由（[apisix.yaml](../deploy/apisix/apisix.yaml)、`deploy/k8s/50-edge/routes/`）

| 路径 | 上游 | 鉴权 |
|---|---|---|
| `/api/v1/auth/*`（登录/注册/换发） | `biz-service-noretry` | 否（20 次/分钟/IP） |
| `POST /api/v1/auth/ws-ticket` | `biz-service-noretry` | 是（换发 60s 一次性 `tk_` 票据） |
| `POST /api/v1/auth/logout` | `biz-service-noretry` | 是 |
| `/api/v1/scores/*` | `ai-query` | 是（统一四维客观评分单查与批量接口） |
| `/api/v1/ai/*` | `ai-query` | 是（网关剥离伪造头并注入可信 `X-User-Id`） |
| `/api/v1/rum` | `hq-gateway` | 否（匿名上报，SLRU+TTL 按 IP 限流，120 次/分钟/IP） |
| `/api/*` | `biz-service` | 是 |
| `/ws` | `ws-gateway` | 由 `ws-gateway` 统一校验（一次性 `tk_` 票据优先，兼容 JWT） |
| `/api/v1/admin/*`、`/internal/*`（除 `/internal/hooks/*`） | — | 公网 403 |
| `/status`、`/status/*` | `status-page` | 否 |
| `/*` | `web`（Caddy：SPA 回退；hash 资源 1 年 immutable，入口 no-cache） | 否 |

## 安全说明

- WS 握手已全面使用 `POST /api/v1/auth/ws-ticket` 一次性 60s `tk_` 票据，避免在 URL 查询串暴露长效 access token。
- 生产环境建议配合边缘 HTTPS + 严格 CSP 部署；如需进一步降低 XSS 风险，可将 refresh token 演进为 `HttpOnly; Secure; SameSite=Lax` Cookie。

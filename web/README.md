# web/ 前端独立 Monorepo（pc-web、h5、admin）

React 19 + Vite + TypeScript，npm workspaces。工程规范对齐 openmodel `frontend-console`：
`app → features → shared` 分层、TanStack Query 管服务端状态、ky 统一请求层、Biome + Vitest 门禁。
界面库保留 AntD 6 / AntD Mobile 5（行情表格与表单场景成熟，不迁 shadcn）。

| 应用 | 技术栈 | 页面 | 部署 |
|---|---|---|---|
| `pc-web/` | AntD 6 + klinecharts 10 | 登录/注册、实时行情、K线（历史 + 实时 1m 聚合）、AI 选股（条件编排器）、告警中心、规则管理 | 镜像 `web`，根路径 `/` |
| `h5/` | AntD Mobile 5 | 登录、行情、AI 选股（轻编排）、告警中心 | 镜像 `web`，子路径 `/h5/` |
| `admin/` | AntD 6 | 邮件/短信/LLM 渠道、few-shot 样本、质量报表、套餐发放 | 仅内网 dev，不进镜像 |

## 包分层

```
packages/shared      契约类型、条件 schema v2 纯函数、格式化、涨跌色令牌（无 React）
packages/api-client  ApiClient（ky：信封解析 + Bearer + 401 单飞换发）、QuoteSocket（WS 协议）
packages/web-core    会话 store、TanStack Query 配置/查询键、实时数据层、错误文案（pc/h5 共用）
apps/*/src
  app/        路由清单（route-manifest，菜单/TabBar 由此派生）、守卫、布局、Provider、全局样式
  features/   按业务切片：<name>/{api,lib,model,ui}/ + index.ts（对外只经 index.ts）
  shared/     应用级单例（session/api/realtime/queryClient）与通用 UI
```

分层由 `biome.json` 的 `noRestrictedImports` 强制：shared 不得依赖 features/app，features 不得依赖 app，
跨 feature 只能 `@/features/<name>`，packages 不得依赖 app 内别名。

## 状态归属

- **服务端数据**（规则、AI 元数据、K 线历史、管理台各列表）一律 TanStack Query；写操作用
  `useInvalidatingMutation` 按查询键前缀失效。失败重试仅 5xx/网络 1 次，mutation 不重放。
- **会话**：`createSessionStore` 是 token 的唯一来源；ApiClient 与 WS 都从这里读，换发结果写回这里。
- **实时数据**（行情、告警、连接状态）：`createRealtime` 的 zustand store；组件按标的细粒度订阅。
- **本地偏好**：主题（`hq-ui`）。

## 实时契约（docs/04 §7，冻结项）

`QuoteSocket` + `createRealtime` 实现全部客户端约定：

- 30s 心跳；断线 1s 起指数退避（上限 60s）+ 抖动；`sys/drain` 立即重连到其它实例；
- 订阅按标的**引用计数**（多页面共享同一标的互不干扰），重连后恢复全量订阅；
- 连上即 REST 校准快照（按 ts 取新，乱序无害）并按游标分页补拉未 ACK 告警；
- 告警按 `deliveryId` 去重（WS 推送与 REST 补拉共用一个去重集合）；
- **ACK = 送达回执**：每次收到（含重发、含补拉项）都经 WS 回执，且按上行帧上限的一半限速，
  避免告警突发触发服务端 20 帧/秒断连。告警中心的「已读」只是本地阅读状态，不再调用 ACK 接口；
- 页面不可见 unsub 全部行情、仅保留告警通道；恢复可见后重新订阅并校准快照；
- 登出断连并清空行情/告警/去重集合与查询缓存，避免跨账号串数据。

## 命令（在 `web/` 目录下执行，或从仓库根使用 `make web-*`）

```bash
cd web
npm ci                    # 安装前端 workspace 依赖
npm run dev:pc            # 23031（dev 代理：/api/v1/ai→ai-query:23041，/api→biz:23026，/ws→ws-gateway:23024）
npm run dev:h5            # 23032（同上）
npm run dev:admin         # 5175（/notify /ai /biz 直连内网服务，不经 APISIX）
npm run check             # Biome lint + format
npm run typecheck         # 三端 tsc --noEmit
npm test                  # Vitest（packages + pc-web + h5）
npm run build             # 三端生产构建
cd .. && make web-image   # docker build -f deploy/docker/web.Dockerfile（pc + h5，Caddy 托管）
```

CI（`.github/workflows/ci.yml` web 任务）依次跑 check → typecheck → test → build。

## 生产路由（deploy/apisix/apisix.yaml、deploy/k8s/50-edge/apisix-routes.yaml）

| 路径 | 上游 | JWT |
|---|---|---|
| `/api/v1/auth/*`（登录/注册/换发） | biz-service | 否（20 次/分钟/IP） |
| `/api/v1/auth/ws-ticket` | biz-service | 是（换 60s 一次性 `tk_` 票据） |
| `/api/v1/ai/*` | ai-query | 是 |
| `/api/*` | biz-service | 是 |
| `/ws` | ws-gateway | 由 `ws-gateway` 统一校验（一次性 `tk_` 票据或 JWT） |
| `/internal/*` | — | 403 |
| `/*` | web（Caddy：SPA 回退；hash 资源 1 年 immutable，入口 no-cache） | 否 |

## 已知风险与后续优化

- access/refresh token 存 localStorage：XSS 可读取；后续可结合 `biz-service` 将 refresh token 升级为 httpOnly cookie（WS 已升级为 `POST /api/v1/auth/ws-ticket` 一次性 60s `tk_` 票据）。
- 规则表单的标的仍是演示自选池（`DEMO_SYMBOLS`），待接 `/api/v1/quote/search`。
- 快照接口不回填 `symbol` 时，前端仅在条数与请求一致时按下标对齐，否则丢弃该批（宁缺勿错）；
  建议 biz-service 在快照响应中回填 `symbol`。

# Batch 2 任务书（12 路并行 · AI 对话路由 / PC 五域 / H5 两域 / 观测面板 / 契约 / 冒烟脚本 / 发版文档）

> **执行时机**：仅在 Batch 1 全部 12 路合入 `master` 且 Gate 1 全绿后启动！
> **先读**：[SPEC.md](./SPEC.md) §1（硬红线）。**只读你自己的章节**，严禁修改 `Owned Files` 白名单外的文件！

---

## §P2-13：`p2-ai-chat-api`（AIQuery 20 条件 + 14 排序 + 频次预览路由 + 结果感知多轮追问）
- **Owned Files**：
  - `services/ai-query/app/application/**`
  - `services/ai-query/app/api/**`
  - `services/ai-query/app/infrastructure/fewshot.py`
  - `services/ai-query/app/tests/test_p2_ai_chat_api.py`（新建）
- **必改项**：
  1. `app/api/routes.py` & `/api/v1/ai/meta`：
     - 将 Batch 1 新增的 6 类条件（`ABOVE_MA`/`VOL_RATIO_ABOVE`/`AMPLITUDE_ABOVE`/`CONSEC_DOWN`/`MACD_DEATH`/`LIMIT_UP`）与 14 种排序选项（含 `pe_asc`/`pe_desc`/`market_cap_desc`/`market_cap_asc`/`turnover_desc`/`main_inflow_desc`/`roe_desc`/`vol_ratio_desc`/`rsi_asc`/`amplitude_desc`）注册到 `/api/v1/ai/meta`；
     - 新增 `POST /api/v1/ai/preview-frequency` 路由，调用 `ClickHouseReader.preview_frequency()` 返回近 30 天日均命中数、最大/最小与趋势数组；
  2. `app/application/nl2cond.py` & `app/infrastructure/fewshot.py`：
     - 更新 `SYSTEM_PROMPT`、`CHAT_SYSTEM_PROMPT` 与 `FEW_SHOTS` 覆盖全部 20 类条件与 14 种排序；
     - `_screen_rows()` 完整合并 `symbol_meta` 基本面字段（`pe_ttm`/`pb`/`market_cap`/`turnover_rate`/`volume_ratio`/`main_net_inflow`/`main_inflow_pct`/`roe`/`concepts`）与 ClickHouse 指标字段，并在基本面排序时调用 `sort_rows_by_fundamental`；
     - `chat()` 接受可选 `prev_summary`（仅白名单精简摘要：命中总数、平均涨跌幅、Top3 行业、前 5 只标的快照），当用户追问“刚才这批票里哪个行业最多/对比前两只”时，允许返回 `mode="explain"` 的**纯客观数据对比说明**（严禁投资建议），不再直接报 `unsupported`；
  3. 补齐 `test_p2_ai_chat_api.py` 回归单测。
- **验收**：`python3 -m pytest services/ai-query/app/tests -q`

---

## §P2-14：`p2-pc-screener`（PC AI 选股工作台 70→95 分全面跃迁）
- **Owned Files**：`web/apps/pc-web/src/features/screener/**`
- **必改项**：
  1. **可视化 `ScreenFilters` 筛选栏**：新建折叠面板组件 `ui/filter-panel.tsx`，提供排除 ST 开关、4 大板块多选、行业/概念标签输入、PE/PB/市值/ROE/换手率/量比/主力净流入数值区间，**与 AI 对话解析出的 `filters` 双向同步**；
  2. **8 套精选模板库 + 我的收藏方案**：新建 `ui/template-gallery.tsx`，一键套用 `@hq/shared` 的 `SCREENER_TEMPLATES` 并支持用户把当前条件+过滤收藏到 `localStorage` 一键复跑；
  3. **结果表动态列 + 专业工具栏**：
     - 根据命中的条件与过滤自动展示基本面/指标列（PE、PB、市值、换手率、主力净流入、ROE、RSI14、量比、连涨、振幅）+ 列显隐勾选 Popover；
     - 工具栏新增：返回条数选择（20/50/100/200）、**一键导出 CSV**（调用 `rowsToCsv`）、**勾选批量加自选**（调用 `@hq/web-core` 统一 `watchlistStore.addSymbols` 与行情页实时打通）；
  4. **升级多轮对话体验**：支持气泡式对话历史 + **撤回上一轮**（快照栈回退 `cond`/`filters`/`sortBy`）+ 把 `result.summary` 精简传给 `api.aiChat({ prev_summary })`；
  5. **保存雷达内嵌 30 天命中频次预览**：打开「保存为策略雷达」弹窗时自动调用 `api.aiPreviewFrequency()` 展示近 30 天日均命中数与过频警告（如日均 > 30 只提示收紧阈值）；
  6. 补齐对应 Vitest 单测。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:pc`

---

## §P2-15：`p2-pc-chart`（PC K 线叠加均线/指标副图 + 预警价格横线 + 点图快捷设预警）
- **Owned Files**：`web/apps/pc-web/src/features/chart/**`
- **必改项**：
  1. 在 K 线页新增主图均线开关（MA5/MA10/MA20/MA60）与副图指标切换（成交量 / MACD / RSI）；
  2. 拉取当前用户在当前标的上的活跃价格类预警规则，在 K 线图上绘制对应价格的水平参考线（标注阈值与方向）；
  3. 提供「快捷按当前价 / 价格线建预警」快捷入口（直接调 `api.createRule`），补齐单测。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:pc`

---

## §P2-16：`p2-pc-market`（PC 行情页自选分组、批量操作与 WS 延迟徽章）
- **Owned Files**：`web/apps/pc-web/src/features/market/**`
- **必改项**：
  1. 增强自选股列表：接入 `@hq/web-core` 统一 `watchlistStore`，支持多分组 Tab（默认分组 + 自定义分组持久化，与选股页「批量加自选」实时联动）、一键批量移除、按涨跌幅/成交额前端排序、价格变动瞬间红绿高亮微动效；
  2. 顶部展示实时 WS 连接状态与 RTT 延迟徽章（取自 `wsClient` `lastRttMs`）；
  3. 补齐单测。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:pc`

---

## §P2-17：`p2-pc-rules`（PC 规则 Dry-Run 试跑、批量启停/克隆与新条件类型）
- **Owned Files**：`web/apps/pc-web/src/features/rules/**`
- **必改项**：
  1. 规则列表新增勾选栏 + 顶部「批量启用 / 批量暂停」（调用 `api.batchToggleRules`）；每行新增「克隆」与「试跑 Dry-Run」按钮（调用 `api.dryRunRule` 弹窗展示当前实时快照值 vs 阈值与是否立即命中）；
  2. 规则创建/编辑表单补充 `AMPLITUDE_ABOVE`（振幅）与 `LIMIT_UP`（涨停）条件支持；
  3. 补齐单测。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:pc`

---

## §P2-18：`p2-pc-hooks`（PC Hooks 页：端点健康度、静默时段 DND、聚合窗口与模板实时预览）
- **Owned Files**：`web/apps/pc-web/src/features/hooks/**`
- **必改项**：
  1. `MultiEndpointsTab` 列表展示每个端点的健康状态徽章（`healthy` 绿 / `degraded` 红 + 连续失败次数 + 一键「测试恢复」调用 Test Ping）；
  2. 新增/编辑端点表单补齐：**静默时段（Quiet Hours，开始/结束时间 + 时区）**、**短窗口聚合秒数（0=即时 / 10s / 30s / 60s）**；
  3. 在端点表单内嵌**「Webhook 模板实时预览」**：编辑 `templateBody` 时实时调用 `renderHookTemplatePreview`（或服务端 `previewWebhookTemplate`）用模拟股票数据高亮展示最终 JSON / 飞书卡片 / 钉钉 Markdown；
  4. 补齐单测。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:pc`

---

## §P2-19：`p2-h5-screener`（H5 AI 选股同步升级：模板库、撤回上一轮、指标卡片与频次预览）
- **Owned Files**：`web/apps/h5/src/features/screener/**`
- **必改项**：
  1. 顶部增加横向滑动「精选策略模板」胶囊（复用 `@hq/shared` `SCREENER_TEMPLATES`）与「撤回上一轮」按钮；
  2. 选股结果卡片补充展示关键基本面/指标徽章（PE、市值、主力净流入、RSI14、连涨天数，有值即显）；
  3. 「保存为策略雷达」弹窗接入 `api.aiPreviewFrequency()` 展示近 30 天日均命中数；
  4. 补齐单测。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:h5`

---

## §P2-20：`p2-h5-rules-quotes`（H5 行情搜索框 + 规则 Dry-Run 试跑 + WS 延迟指示）
- **Owned Files**：`web/apps/h5/src/features/{quotes,rules,alerts}/**`
- **必改项**：
  1. `quotes/` 新增顶部搜索栏接入 `api.searchQuotes()` 按代码/名称搜索添加自选，并展示 WS RTT 延迟标签；
  2. `rules/` 每条规则新增「试跑」按钮调用 `api.dryRunRule()` 用 Toast/Modal 展示实时快照对比结果；
  3. 补齐单测。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:h5`

---

## §P2-21：`p2-obs-dashboards`（补全背压/端到端延迟/端点熔断告警规则与 Grafana 面板）
- **Owned Files**：`deploy/observability/**`
- **必改项**：
  1. `deploy/observability/prometheus/rules.yml`：新增告警规则覆盖 Batch 1 新增的核心指标：`QuotePushQueueBacklog`（`quote_push_queue_depth` 持续升高）、`TickE2ELatencyHigh`（`quote_push_tick_e2e_latency_ms` / `ws_push_e2e_latency_ms` P99 > 1500ms）、`WsSlowConsumerDropSpike`（`ws_slow_consumer_drops_total` 突增）、`NotifyEndpointDegraded`（`notify_endpoint_degraded_total` 增长）；
  2. 同步补充对应 Grafana 面板 JSON（保持 JSON 合法性与既有面板 ID 稳定）。
- **验收**：Python 校验 `deploy/observability/**` 全部 YAML & JSON 文件语法无误。

---

## §P2-22：`p2-proto-fixtures`（更新共享条件夹具与契约文档至 20 类条件与新端点）
- **Owned Files**：`proto/fixtures/**`, `docs/architecture/04-数据模型与接口契约.md`
- **必改项**：
  1. 在 `proto/fixtures/conditions.v2.json` 中严格按语义区分写入（避免打挂 `biz-service` `RuleConditionValidatorTest`）：
     - 4 类日频查询专属条件（`ABOVE_MA`、`VOL_RATIO_ABOVE`、`CONSEC_DOWN`、`MACD_DEATH`）**只加入 `valid_query`**；
     - 2 类实时可订阅条件（`AMPLITUDE_ABOVE`、`LIMIT_UP`）同时加入 `valid_query` 与 `valid_rule`（`INDICATOR` 形态）；
     - 改完必须确认 `pytest services/ai-query/app/tests/test_condition.py`、`mvn -q -Dtest=RuleConditionValidatorTest test`、`cd web && npm test` 三端夹具全绿！
  2. 在 `docs/architecture/04-数据模型与接口契约.md` 补充记录 `POST /api/v1/ai/preview-frequency`、`POST /api/v1/rules/dry-run`、`POST /api/v1/rules/batch-status`、`POST /api/v1/hooks/endpoints/preview-template`、`POST /api/v1/admin/users/{id}/disable` 与 `V6` 表字段。
- **验收**：JSON 校验 + `python3 scripts/docs/check-links.py`

---

## §P2-23：`p2-e2e-smoke-script`（新建一键全链路端到端冒烟验证脚本）
- **Owned Files**：`scripts/ops/smoke_e2e.py`（新建）
- **必改项**：
  1. 新建零第三方依赖（仅 Python 标准库 `urllib`）的全链路端到端冒烟脚本 `scripts/ops/smoke_e2e.py`：
     - 支持 `--mode lite|full`、`--dry-run` 与环境变量覆盖各服务端口；
     - 依次校验：PostgreSQL/ClickHouse/Redis 连通性、核心服务 `/healthz` & `/readyz`、`ai-query` `/api/v1/ai/meta` + `/screen` + `/preview-frequency`、`biz-service` 登录/规则 Dry-Run/策略雷达创建/模板预览、`notify` Webhook Test Ping（校验 `X-Trace-Id` 透传），输出清晰通过/跳过/失败清单与非零退出码。
- **验收**：`python3 scripts/ops/smoke_e2e.py --help && python3 scripts/ops/smoke_e2e.py --dry-run`

---

## §P2-24：`p2-release-v030-docs`（更新产品文档、可观测手册与 CHANGELOG 收口）
- **Owned Files**：`CHANGELOG.md`, `docs/product/14-AI选股与Hooks订阅核心演进方案.md`, `docs/ops/observability/observability.md`, `docs/README.md`
- **必改项**：
  1. 将本轮「AIQuery 95 分跃迁 + 订阅推送/Hooks 引擎增强 + 遗留清零 + 端到端冒烟」整理写入 `CHANGELOG.md` 的 `[Unreleased]` 段落（暂不修改 `VERSION`）；
  2. 更新 `docs/product/14-AI选股与Hooks订阅核心演进方案.md` 同步已落地的 20 类条件、14 排序、DND/聚合推送、端点健康度、受控回放与背压指标状态；
  3. 更新 `docs/ops/observability/observability.md` 登记新增的背压/延迟/端点健康指标与告警；
  4. 运行 `make release-check` 确保迁移、版本号、48+ 份文档相对链接全部 0 错误。
- **验收**：`make release-check`

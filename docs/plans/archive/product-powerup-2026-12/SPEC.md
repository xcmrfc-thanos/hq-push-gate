# Spec：双核产品跃迁（AIQuery 95 分 + 订阅推送/Hooks 引擎）与全栈协同优化（2 × 12 路并行 Swarm 版）

> **目标执行模型**：`DeepSeek-V4.1-Flash-1214`（Coordinator 分两批、每批 **12 个目录/模块严格隔离 Worker** 并行）
> **核心主线**：
> 1. **AIQuery 体验跃迁（70→95 分）**：条件 14→20 类、排序 6→14 种、透出全量基本面/指标列、近 30 天日均命中频次预览、结果感知多轮追问、PC 可视化 `ScreenFilters` 面板 + 动态列 + CSV 导出 + 8 套精选模板库 + 气泡对话撤回；
> 2. **订阅推送 & Hooks 引擎强化**：静默时段（Quiet Hours DND）、10s 高频突发聚合合并推送（Batch Digest）、端点健康度监控与自动熔断、Mustache 模板实时预览、规则 Dry-Run 试跑与批量操作、WS 背压/延迟观测与 VIP 缓存回源兜底；
> 3. **全栈协同优化与遗留清零**：清零上一轮 3 条非阻断遗留（管理端禁用账号闭环、`PrivacyService` Outbox 持久重试、策略雷达 `exit` 失败保底重试），补齐 K 线叠加均线/预警横线、受控 Kafka 回放脚本、多周期对账与一键端到端冒烟脚本。

---

## 1. 硬红线（所有 24 个 Worker 必须遵守）

1. **严禁越界写文件**：每个 Worker 只允许修改本切片 `Owned Files` 白名单内的文件；Batch 1 涉及的跨切片接口变更须保持旧签名向后兼容，确保 12 路并行独立编译全绿。
2. **严守产品与安全边界**：AIQuery 的一切统计/对比追问仅做**基于真实筛选数据的客观汇总**，绝不输出买卖点推荐或投资建议，附免责声明；所有新增 SQL 必须 100% 参数化白名单绑定，零拼接用户输入。
3. **不破既有契约与单测**：严禁删弱既有测试，每个切片的新增能力必须配回归单测，确保 `make check` / `pytest` / `mvn test` / `web-check` 全绿。
4. **控输出省账单（适配 `DeepSeek-V4.1-Flash-1214`）**：每个 Worker **只读本文件 §1 和 `batch-1.md` / `batch-2.md` 中自己的单章**，最终汇报限 **8 行以内**。

---

## 1.5 跨切片冻结契约表（Batch 1 / Batch 2 共享协议，严禁私自改字段名！）

> 多路并行 Worker 必须 100% 严格对齐以下字段名、类型与 JSON 结构，杜绝跨切片联调不匹配：

| 共享面 | 冻结契约（精确字段名与形态） | 生产方 → 消费方 |
|---|---|---|
| **PG V6 迁移列** | `user_webhook_endpoint` 新增：`quiet_hours_json TEXT`、`batch_window_sec INTEGER NOT NULL DEFAULT 0`、`health_status VARCHAR(16) NOT NULL DEFAULT 'healthy'`、`consecutive_failures INTEGER NOT NULL DEFAULT 0`、`last_error_at TIMESTAMPTZ`；`user_vip` 新增：`quiet_hours_json TEXT`、`daily_push_limit INTEGER NOT NULL DEFAULT 0`（查询须用 `COALESCE` 兼容未迁移单测库） | `p1-migrations-v6` → `p1-notify-digest-dnd` / `p1-biz-rules-radar` |
| **静默时段 JSON** | `quiet_hours_json` 固定形态：`{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}`（支持跨午夜，`null`/空串=关闭） | `p1-biz-rules-radar` / `p2-pc-hooks` → `p1-notify-digest-dnd` |
| **注销 Outbox 事件** | `aggregate_type='USER'`、`aggregate_id=<userId>`、`event_type='USER_DATA_DELETE'`、`event_key='user-delete:<userId>'`、`payload={"user_id":"<userId>"}` | `p1-biz-admin-users` → `p1-outbox-user-delete` → `notify` |
| **内部权益回源** | `GET /internal/v1/entitlement/{uid}`（校验 `X-Internal-Token`）→ `{"code":0,"msg":"ok","data":{"plan_type":"vip1","expire_time":1790000000000}}` | `p1-biz-admin-users` → `p1-ws-gateway-obs` |
| **AI 频次预览** | `POST /api/v1/ai/preview-frequency` 请求 `{condition, filters?, market?, days?}` → 响应 `{code:0, data:{days, avg_daily, max_daily, min_daily, recent:[{date, hits}], note?}}` | `p1-ai-domain-sql` / `p2-ai-chat-api` → `p1-web-pkgs-v3` / `p2-pc-screener` / `p2-h5-screener` |
| **规则 Dry-Run / 批量** | `POST /api/v1/rules/dry-run` → `{code:0, data:{matched, currentPrice, currentPct, currentVolume, currentAmount, reason}}`；`POST /api/v1/rules/batch-status` 请求 `{ids:[...], status:0\|1}` | `p1-biz-rules-radar` → `p1-web-pkgs-v3` / `p2-pc-rules` / `p2-h5-rules-quotes` |
| **端点模板预览** | `POST /api/v1/hooks/endpoints/preview-template` 请求 `{endpointType, templateBody}` → `{code:0, data:{rendered, sample}}` | `p1-biz-rules-radar` → `p1-web-pkgs-v3` / `p2-pc-hooks` |
| **管理端用户治理** | `GET /api/v1/admin/users?keyword=&status=&limit=20&offset=0`；`POST /api/v1/admin/users/{id}/disable` & `/enable` | `p1-biz-admin-users` → `p1-web-admin-users` |
| **WS 确认与 RTT 帧** | `{"type":"sub_ack","data":{"action":"subscribe","count":3}}`；客户端 `{"type":"ping","data":{"client_ts":1730000000000}}` → 服务端 `{"type":"pong","data":{"client_ts":1730000000000}}` | `p1-ws-gateway-obs` → `p1-web-pkgs-v3` / `p2-pc-market` / `p2-h5-rules-quotes` |
| **前端共享自选存储** | `@hq/web-core` 暴露统一 `watchlistStore`（`groups` / `activeGroupId` / `addSymbols(groupId, symbols)` / `removeSymbols` / `createGroup`）供 PC 选股/行情/H5 共享，杜绝两套 localStorage | `p1-web-pkgs-v3` → `p2-pc-screener` / `p2-pc-market` / `p2-h5-rules-quotes` |

---

## 2. 两批 × 12 路并行拓扑（Batch 内 100% 零文件重叠）

```mermaid
flowchart TB
  subgraph B1["Batch 1：12 路并行（V6 迁移 / AI 底层 / 脚本 / Go 推送与可观测 / Flink / biz 后端 / 前端包与管理台）"]
    direction LR
    P01["01 p1-migrations-v6"]
    P02["02 p1-ai-domain-sql"]
    P03["03 p1-scripts-ops"]
    P04["04 p1-quote-push-obs"]
    P05["05 p1-ws-gateway-obs"]
    P06["06 p1-notify-digest-dnd"]
    P07["07 p1-outbox-user-delete"]
    P08["08 p1-flink-conditions"]
    P09["09 p1-biz-admin-users"]
    P10["10 p1-biz-rules-radar"]
    P11["11 p1-web-pkgs-v3"]
    P12["12 p1-web-admin-users"]
  end

  G1{{"Gate 1 全量合入与四门禁验收"}}

  subgraph B2["Batch 2：12 路并行（AI 对话路由 / PC 5 域 / H5 2 域 / 观测面板 / 契约 / 冒烟脚本 / 发版文档）"]
    direction LR
    P13["13 p2-ai-chat-api"]
    P14["14 p2-pc-screener"]
    P15["15 p2-pc-chart"]
    P16["16 p2-pc-market"]
    P17["17 p2-pc-rules"]
    P18["18 p2-pc-hooks"]
    P19["19 p2-h5-screener"]
    P20["20 p2-h5-rules-quotes"]
    P21["21 p2-obs-dashboards"]
    P22["22 p2-proto-fixtures"]
    P23["23 p2-e2e-smoke-script"]
    P24["24 p2-release-v030-docs"]
  end

  G2{{"Gate 2 最终全量验收"}}

  B1 --> G1 --> B2 --> G2
```

---

## 3. 24 个 Worker 切片与目录所有权总表

### Batch 1（12 路同时启动，详细任务见 [batch-1.md](./batch-1.md)）

| # | Worker 名 | 章节 | 严格 `Owned Files` 白名单 | 独立验收命令 |
|---|---|---|---|---|
| 01 | `p1-migrations-v6` | §P1-01 | `migrations/postgres/V6__push_dnd_health_and_admin.sql`（新建） | `python3 scripts/migrate/verify_migrations.py` |
| 02 | `p1-ai-domain-sql` | §P1-02 | `services/ai-query/app/domain/**`, `services/ai-query/app/infrastructure/clickhouse.py`, `services/ai-query/app/infrastructure/symbol_repo.py`, `services/ai-query/app/tests/test_p1_ai_domain_sql.py` | `python3 -m pytest services/ai-query/app/tests -q` |
| 03 | `p1-scripts-ops` | §P1-03 | `scripts/ops/replay_kafka_ticks.py`（新建）, `scripts/reconcile/kline_reconcile.py`, `scripts/daily/compute_daily_indicators.py`, 及对应测试 | `python3 -m pytest services/ai-query/app/tests -q` + 脚本 `--help`/`--dry-run` |
| 04 | `p1-quote-push-obs` | §P1-04 | `services/quote-push/**` | `go test -race ./services/quote-push/...` |
| 05 | `p1-ws-gateway-obs` | §P1-05 | `services/ws-gateway/**` | `go test -race ./services/ws-gateway/...` |
| 06 | `p1-notify-digest-dnd` | §P1-06 | `services/notify/**` | `go test -race ./services/notify/...` |
| 07 | `p1-outbox-user-delete` | §P1-07 | `services/outbox-publisher/**` | `go test -race ./services/outbox-publisher/...` |
| 08 | `p1-flink-conditions` | §P1-08 | `services/flink/**` | `(cd services/flink && mvn -q test)` |
| 09 | `p1-biz-admin-users` | §P1-09 | `biz-service`：`{Admin,Privacy,Token}Service`、`UserMapper`、`AdminController`、`InternalEntitlementController`（新建）+ 对应单测 | `(cd services/biz-service && mvn -q test)` |
| 10 | `p1-biz-rules-radar` | §P1-10 | `biz-service`：`{Rule,RuleConditionValidator,StrategyRadar,WebhookEndpoint}`、`application/radar/**`、`{WebhookEndpoint,WebhookEndpointMapper,StrategyRadarMapper}`、`{Rules,WebhookEndpoint,Radar}Controller` + 对应单测 | `(cd services/biz-service && mvn -q test)` |
| 11 | `p1-web-pkgs-v3` | §P1-11 | `web/packages/**` | `(cd web && npm run check && npm run typecheck && npm test)` |
| 12 | `p1-web-admin-users` | §P1-12 | `web/apps/admin/**` | `(cd web && npm run check && npm run typecheck && npm run build:admin)` |

### Batch 2（Gate 1 绿灯后 12 路同时启动，详细任务见 [batch-2.md](./batch-2.md)）

| # | Worker 名 | 章节 | 严格 `Owned Files` 白名单 | 独立验收命令 |
|---|---|---|---|---|
| 13 | `p2-ai-chat-api` | §P2-13 | `services/ai-query/app/application/**`, `services/ai-query/app/api/**`, `services/ai-query/app/infrastructure/fewshot.py`, `services/ai-query/app/tests/test_p2_ai_chat_api.py` | `python3 -m pytest services/ai-query/app/tests -q` |
| 14 | `p2-pc-screener` | §P2-14 | `web/apps/pc-web/src/features/screener/**` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:pc)` |
| 15 | `p2-pc-chart` | §P2-15 | `web/apps/pc-web/src/features/chart/**` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:pc)` |
| 16 | `p2-pc-market` | §P2-16 | `web/apps/pc-web/src/features/market/**` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:pc)` |
| 17 | `p2-pc-rules` | §P2-17 | `web/apps/pc-web/src/features/rules/**` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:pc)` |
| 18 | `p2-pc-hooks` | §P2-18 | `web/apps/pc-web/src/features/hooks/**` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:pc)` |
| 19 | `p2-h5-screener` | §P2-19 | `web/apps/h5/src/features/screener/**` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:h5)` |
| 20 | `p2-h5-rules-quotes` | §P2-20 | `web/apps/h5/src/features/{quotes,rules,alerts}/**` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:h5)` |
| 21 | `p2-obs-dashboards` | §P2-21 | `deploy/observability/**` | YAML/JSON 合法性校验 |
| 22 | `p2-proto-fixtures` | §P2-22 | `proto/fixtures/**`, `docs/architecture/04-数据模型与接口契约.md` | JSON 校验 + `python3 scripts/docs/check-links.py` |
| 23 | `p2-e2e-smoke-script` | §P2-23 | `scripts/ops/smoke_e2e.py`（新建） | `python3 scripts/ops/smoke_e2e.py --help` + 语法/自测 |
| 24 | `p2-release-v030-docs` | §P2-24 | `CHANGELOG.md`, `docs/product/14-AI选股与Hooks订阅核心演进方案.md`, `docs/ops/observability/observability.md`, `docs/README.md` | `make release-check` |

---

## 4. Coordinator 门禁与派发提示词

### Gate 1（Batch 1 合入后）& Gate 2（Batch 2 合入后）
```bash
make check
python3 -m pytest services/ai-query/app/tests -q
(cd services/biz-service && mvn -q test)
(cd services/flink && mvn -q test)
make web-check && (cd web && npm run build)
bash scripts/security/verify-pins.sh
python3 scripts/security/check-k8s-hardening.py
```

### 给 Coordinator 的直接派发提示词
> 请严格按 `docs/plans/archive/product-powerup-2026-12/SPEC.md` 编排执行两批 × 12 路并行 Swarm（计划已归档）：
> 1. 先以 `workspace: "share"` 一次性并行拉起 Batch 1 全部 12 个 Worker（`p1-migrations-v6` ~ `p1-web-admin-users`），每个 Worker 只读 `SPEC.md` §1 和 `batch-1.md` 中自己的单章，严禁越界改文件，汇报限 8 行以内；
> 2. Batch 1 全部完成后逐一 cherry-pick 合入 `master` 并跑通 Gate 1；
> 3. Gate 1 全绿后，以 `workspace: "share"` 一次性并行拉起 Batch 2 全部 12 个 Worker（`p2-ai-chat-api` ~ `p2-release-v030-docs`），每个 Worker 只读 `SPEC.md` §1 和 `batch-2.md` 中自己的单章；
> 4. Batch 2 全部完成后合入 `master` 并跑通最终 Gate 2，确认全绿后汇报汇总（暂不升 `VERSION`、不打 tag，等本机冒烟后发版）。

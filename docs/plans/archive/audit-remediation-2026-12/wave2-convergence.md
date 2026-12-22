# Wave 2 任务书：架构收敛（推送双轨合一、数据管道、前端工作台与运维调度）

> **前置条件**：Wave 1 已合入主分支且 Gate 1 全绿。
> **并行度**：本波次包含 4 个完全无文件冲突的并行 Worker：`w2-push-unify`（§W2-A）、`w2-data-pipe`（§W2-B）、`w2-frontend`（§W2-C）、`w2-ops-cron`（§W2-D）。

---

## §W2-A：`w2-push-unify`（推送双轨合一 + 策略雷达重构 + 账号绑定修复）

### Owned Files（仅允许修改以下路径）
- `services/notify/**`
- `services/biz-service/src/main/java/com/hqpush/biz/BizApplication.java`
- `services/biz-service/src/main/java/com/hqpush/biz/application/StrategyRadarService.java`
- `services/biz-service/src/main/java/com/hqpush/biz/application/WebhookEndpointService.java`
- `services/biz-service/src/main/java/com/hqpush/biz/application/CommerceService.java`
- `services/biz-service/src/main/java/com/hqpush/biz/application/RetentionScheduler.java`
- `services/biz-service/src/main/java/com/hqpush/biz/application/RetentionService.java`
- `services/biz-service/src/main/java/com/hqpush/biz/domain/StrategyRadarMapper.java`
- `services/biz-service/src/main/java/com/hqpush/biz/domain/WebhookEndpointMapper.java`
- `services/biz-service/src/main/java/com/hqpush/biz/domain/AlertRule.java`
- `services/biz-service/src/main/java/com/hqpush/biz/domain/AlertRuleMapper.java`
- `services/biz-service/src/main/java/com/hqpush/biz/interfaces/RadarController.java`
- `services/biz-service/src/main/java/com/hqpush/biz/interfaces/WebhookEndpointController.java`
- `services/biz-service/src/main/java/com/hqpush/biz/interfaces/CommerceController.java`
- `services/biz-service/src/main/resources/application.yml`
- 对应的单测文件（`*StrategyRadar*Test.java`、`*WebhookEndpoint*Test.java`、`*Commerce*Test.java`、`*Retention*Test.java`）

---

### Task W2-A-1：让实时告警 `notify` `Dispatcher` 接入 `user_webhook_endpoint` 多端点与模板（消除推送双轨割裂）
**背景**：目前 `user_webhook_endpoint` 多端点、企业微信（`wecom`）和自定义 `template_body` 只在策略雷达生效，Flink 实时告警 `Dispatcher` 完全未接入。
1. **`services/notify/internal/repository/pg_store.go`**：
   - `RuleByID` 多查一列 `COALESCE(endpoint_ids_json::text, '')` 存入 `Rule.EndpointIDsJSON`；
   - 新增 `WebhookEndpointsByUser(ctx, userID string) ([]*application.WebhookEndpointRow, error)` 查询 `user_webhook_endpoint WHERE user_id = $1 AND enabled = 1`（对 `v1:` 加密的 `secret` 使用 `s.ring.Decrypt` 解密，未配置 ring 或解密失败记错并跳过该端点不空签）；
   - `InboxService` 将 `rule.EndpointIDsJSON` 透传给 `Dispatcher.DispatchAsync`。
2. **`services/notify/internal/application/dispatcher.go`**：
   - `preferOverride` 的 `switch` 补齐 `"webhook"` 与 `"wecom"`；
   - 新增 `dispatchMultiEndpoints(ctx, delivery, ruleID, endpointIDsJSON, preferOverride)`：
     - 拉取该用户已启用的 `user_webhook_endpoint`；
     - 若 `endpointIDsJSON` 非空，按白名单 ID 过滤；
     - 对每个命中端点：检查 `trading_hours_only`（若为 1 且非对应市场交易时段则跳过）、用 `channel.RenderTemplate` 渲染 `template_body`（提供 `symbol`/`market`/`title`/`detail`/`trigger_time` 变量）、根据 `endpoint_type`（`webhook`/`feishu`/`dd`/`wecom`）走 `d.send()`（复用 3 次指数退避重试 + `notify_send_log` 落库 + `CircuitBreaker` 限流）；
     - 向下兼容：当用户未配置任何 `user_webhook_endpoint` 时，保留原 `maybeWebhook()` 查 `api_developer_config.hook_url` 的回退行为。
3. **`services/notify/internal/transport/internal_api.go`（`/internal/v1/hooks/radar`）**：
   - 将策略雷达推送也接入 `CircuitBreaker` 限额检查、3 次退避重试（仅对网络/5xx/429 重试）与 `notify_send_log` 落库，消除“雷达推送无重试/无熔断/无审计日志”的短板；
   - 明确返回清晰的 `wecom` 错误提示（无账号默认 `wecom` 时提示绑定多端点）。

### Task W2-A-2：重构 `StrategyRadarService`（根治锁早释、500 饥饿、冷却失效、单线程调度）
1. **配置 Spring Scheduler 独立线程池**（`application.yml`）：
   - 配置 `spring.task.scheduling.pool.size: 4`，避免 `pollDueRadars` 阻塞 `CommerceScheduler` 和 `RetentionScheduler`。
2. **消除全局 60s 大锁早释与 >500 饥饿**（`StrategyRadarService.java`、`StrategyRadarMapper.java`）：
   - `StrategyRadarMapper.listDueActive(int limit)` 改为按到期时间优先拉取：`WHERE status = 1 AND (last_run_at IS NULL OR last_run_at + (interval_sec || ' seconds')::interval <= NOW()) ORDER BY last_run_at ASC NULLS FIRST, id ASC LIMIT #{limit}`（每批 200）；
   - 去掉全局大锁，改为**按单雷达粒度**使用 `RedisSchedulerLock` 申请 `lock:radar:{radarId}`（TTL = `Math.max(30, radar.getIntervalSec())` 秒），`runNow()` 与定时调度共用同一把细粒度锁（彻底根治并发重入与残留任务覆写 `last_hits_json`）；
   - 若超时仍未完成，取消对应 `Future` 且不提前释放仍在执行任务的锁（仅在 `evaluate` 自身 `finally` 释放该雷达的锁）。
3. **真正落地 `cooldownSec`、`radar_exit` 与首次静默基线**：
   - 在 Redis（降级 PG）维护每雷达每标的冷却键 `radar:cd:{radarId}:{symbol}`（TTL = `cooldownSec` 秒），入池推送前跳过仍在冷却期的标的；
   - 当 `exited` 非空且用户启用了离池通知（默认支持 `radar_exit`），向 `notify` 推送 `event_type = "radar_exit"`（不再硬编码 `"radar_enter"`）；
   - 新建雷达首次扫描（`last_hits_json == null`）默认仅建立初始命中基线并落库 `last_hits_json`，不立即全量轰炸 100 只标的（`runNow()` 手动触发除外，手动触发立即测试推送）。
4. **修复多市场交易时段与绑定端点删空回落问题**：
   - `isTradingHours(String market)` 按 `market` 区分时区与时段（`A_SHARE`: Asia/Shanghai 周一至周五 09:25–11:30, 13:00–15:00；`HK`: Asia/Hong_Kong 09:30–12:00, 13:00–16:00；`US`: America/New_York 09:30–16:00；`CRYPTO`: 7×24 恒 `true`），不再用 A 股时间误杀美股/港股/加密；
   - 当雷达显式配置了 `endpointIds` 但全部被禁用或删除时，记录一条明确日志（`delivered=0, error_msg="bound endpoints disabled or deleted"`）而非静默推送到非预期的 `channelPrefer`；
   - 创建/更新雷达时校验 `endpointIds` 归属当前用户，并在 `WebhookEndpointMapper` 用单次 `WHERE user_id = #{userId} AND enabled = 1 AND id = ANY(#{ids})` 消除 N+1 查询。
5. **补充 `radar_trigger_log` 留存清理**（`RetentionService.java`、`RetentionScheduler.java`）：
   - 按 `V4` 新建的 `idx_radar_log_cleanup` 索引分批清理超保留期（默认 30 天）的 `radar_trigger_log` 行。

### Task W2-A-3：修复 `CommerceService.bindWebhooks` 与 `GET /api/v1/me/plan` 脱敏回显
- `CommerceService.bindWebhooks()`：仅当请求体字段非 `null` 时更新对应字段（空串 `""` 表示显式清空，`null` 表示保持不变），避免修改单个渠道时清空其余绑定和重置 `channel_default`；
- `GET /api/v1/me/plan`（`CommerceController.java:69-73`）：**必须保留原 `UserVip` 全部既有字段**（`userId`/`planType`/`expireTime`/`h5MaxSub`/`apiMaxSub`/`allowSms`/`channelDefault`，避免破坏前端套餐页与 `CommerceControllerTest`），仅对 `dingtalkWebhook` / `feishuWebhook` 的 `|secret` 后段做脱敏（如仅回显基础 URL 掩码，不把加签密钥原样下发），供前端 `HooksPage` 安全回显绑定状态。

### W2-A 验收命令
```bash
go test -race ./services/notify/...
cd services/biz-service && mvn -q test
```

---

## §W2-B：`w2-data-pipe`（`outbox-publisher` + `ingest-worker` + `KlineService` / `QuoteService` / `RestClient`）

### Owned Files（仅允许修改以下路径）
- `services/outbox-publisher/**`
- `services/ingest-worker/**`
- `services/biz-service/src/main/java/com/hqpush/biz/application/KlineService.java`
- `services/biz-service/src/main/java/com/hqpush/biz/application/QuoteService.java`
- `services/biz-service/src/main/java/com/hqpush/biz/application/AlertProxyService.java`
- `services/biz-service/src/main/java/com/hqpush/biz/interfaces/QuoteController.java`
- `services/biz-service/src/main/java/com/hqpush/biz/interfaces/AuthController.java`
- `services/biz-service/src/main/java/com/hqpush/biz/config/ClickHouseConfig.java`
- 对应单测文件

---

### Task W2-B-1：加固 `services/outbox-publisher`
1. **租约/状态守卫与防崩溃死循环**（`internal/repository/store.go:61-126`、`cmd/outbox-publisher/main.go`）：
   - `ClaimPending` 回收超时 `PROCESSING`（`updated_at < NOW() - 60s`）时自动将 `retry_count = retry_count + 1`，仅认领 `retry_count < maxRetry` 的行（超限行直接置 `DEAD`）；
   - `ClaimPending` 额外返回认领后的 `updated_at`（作为乐观锁 token）；`MarkPublished`、`MarkFailed`、`MarkDead` 的 SQL 均加上 `WHERE id = $1 AND status = 'PROCESSING' AND updated_at = $expected`（防止超时重认领后旧实例将 `PUBLISHED` 覆盖回 `PENDING`）；
   - 不再忽略 `MarkFailed`/`MarkDead` 返回值，记录错误日志与指标。
2. **保护同 `aggregate_id` 发布顺序（防已删规则复活）**：
   - `ClaimPending` 的子查询增加 `AND NOT EXISTS (SELECT 1 FROM outbox_event e2 WHERE e2.aggregate_id = o.aggregate_id AND e2.status IN ('PENDING','PROCESSING') AND (e2.created_at, e2.id) < (o.created_at, o.id))`（命中 V4 新建的 `idx_outbox_agg_open` 索引）。
3. **分离毒丸解析与 Kafka 熔断 + 兼容历史 `DELETE` 载荷 + 优雅退出**：
   - 在 `main.go` 先执行 `buildRuleMsg(evt)` 解析 JSON 与枚举，解析失败属于不可恢复毒丸直接 `MarkDead`，**不进入 `kafkaBreaker.Do`**；
   - 契约 K2 兜底：若 `p.Op == "DELETE"` 且 `p.Market == ""` 或 `p.RuleType == ""`，仍允许构造 `RuleMsg{RuleId: p.RuleID, Version: p.Version, Op: "DELETE"}` 发送，避免历史未删载荷卡死队列；
   - 使用 `sync.WaitGroup` 等待轮询与清理协程完成，先 `srv.Shutdown()` 再 `store.Close()`/`writer.Close()`；在 `internal/config/config.go` 新增 `HTTPAddr: e.Str("HTTP_ADDR", ":23025")` 替换硬编码 `:23025`；启动时调用 `configx.GuardProd` 拦截默认 `PG_DSN`；`CleanupBefore` 使用 `FOR UPDATE SKIP LOCKED`。

### Task W2-B-2：加固 `services/ingest-worker`
1. **优雅停机等待全部三条归档协程**（`services/ingest-worker/cmd/ingest-worker/main.go`）：
   - 用 `sync.WaitGroup` 统一管理 `tickWriter`、`runKlineArchive`、`runAlertArchive`；`<-ctx.Done()` 后先 `wg.Wait()`（确保三条链路都执行完最终 `Flush` 与 `reader.Close()`），最后再 `srv.Shutdown()`、`holder.Close()`、`doris.Close()`。
2. **修复 ClickHouse `PrepareBatch` 连接泄漏与 `/readyz` 假绿**（`internal/repository/clickhouse_store.go:53-98`、`cmd/ingest-worker/main.go`）：
   - `InsertTicks` 与 `InsertKlines` 在 `PrepareBatch` 后用 `committed := false; defer func() { if !committed { _ = stmt.Abort() } }()`，`stmt.Send()` 成功后置 `committed = true`；
   - `/readyz` 改为同时检查 `holder.Ready()` 与 `ckBreaker.State() != resilience.StateOpen`。
3. **优化 `batcher.go` 锁粒度、DLQ 与 Doris 批量写入**：
   - `batcher.Flush` 持锁取出当前批次并立即替换为新空切片（对旧切片引用 `clear` 帮助 GC），在**锁外**执行网络 `write` 与 `commit`；
   - 反序列化失败消息投递 `writer.DeadLetter`（不再静默丢弃）；
   - `DorisStore.InsertAlertEvents` 改为单条多值 `INSERT INTO ... VALUES (...), (...)`（每批最多 200 行）并配置 `db.SetMaxOpenConns(10)`/`SetMaxIdleConns(5)`；
   - 启动时调用 `configx.GuardProd` 拦截默认 ClickHouse 口令。

### Task W2-B-3：修复 `biz-service` `KlineService`、`QuoteService` 与 `RestClient` 治理
1. **`KlineService.java`**（`services/biz-service/src/main/java/com/hqpush/biz/application/KlineService.java`、`QuoteController.java`）：
   - 修复翻页缓存污染：`boolean latestMode = (start == null && end == null);`；
   - 校验 `period` 严格白名单 `{1, 5, 15, 30, 60, 1440}`（非法返回 HTTP 400 `40001`），校验 `limit` 范围 `1..1000`；
   - `latestMode` 下不再用 `lo = 0, hi = Long.MAX_VALUE` 全历史扫描：根据 `period * limit` 计算合理回溯窗口（例如 1m 默认先查近 14 天，结果不足 `limit` 再扩展至 90 天/全量），显著降低 ClickHouse `row_number()` 扫描量；
   - Redis 缓存读写 `try/catch (DataAccessException)` 降级直查 ClickHouse（不因 Redis 抖动直接 500）。
2. **`QuoteService.java`**：
   - 将循环逐个调用 `redis.opsForHash().entries()`（最多 50 次串行 RTT）改为 `redis.executePipelined(...)` 1 次 RTT 批量取回。
3. **`AlertProxyService.java` & `ClickHouseConfig.java` & `AuthController.java`**：
   - `AlertProxyService.pull()/ack()` 改用 `.exchange(...)` 显式处理下游 4xx/503 并透传语义化错误，不再被 `GlobalExceptionHandler` 吞为 500；
   - 为 `RestClient` 配置合理的连接超时（3s）与读超时（8s），避免慢下游无限占满 Tomcat 线程；
   - **新增 Web 端一次性 WS 票据接口 `POST /api/v1/auth/ws-ticket`**（`AuthController.java`）：保留原有 3 参构造器不破坏单测，新增 `@Autowired` 4 参构造器注入 `StringRedisTemplate`（或在测试未注入时 503）；校验当前用户 access JWT，生成 `"tk_" + randomHex(16)` 写入 Redis `open:ws:{ticket}` → `userId`（TTL 60s，直接复用 `ws-gateway` 现有 `TicketAuth` `GETDEL` 通道），返回 `{code:0, msg:"ok", data:{"ticket": ticket, "expires_in": 60}}`（供 `w2-frontend` 调用，彻底消除长效 JWT 进 WS URL Query）。

### W2-B 验收命令
```bash
go vet ./services/outbox-publisher/... ./services/ingest-worker/...
go test -race ./services/outbox-publisher/... ./services/ingest-worker/...
cd services/biz-service && mvn -q test
```

---

## §W2-C：`w2-frontend`（WS 客户端加固 + AI 选股与 Hooks 前端修复）

### Owned Files（仅允许修改以下路径）
- `packages/api-client/**`
- `packages/web-core/**`
- `apps/pc-web/**`
- `apps/h5/**`

---

### Task W2-C-1：加固 `packages/api-client/src/ws.ts` 与 `packages/web-core/src/realtime.ts`
1. **接入一次性 `ws-ticket`，消除长效 JWT 进 URL Query**（`packages/api-client/src/http.ts`、`ws.ts:135-145`、`packages/web-core/src/realtime.ts`）：
   - 在 `ApiClient`（`packages/api-client/src/http.ts`）新增 `wsTicket(): Promise<{ ticket: string; expires_in: number }>` 调用 `POST /api/v1/auth/ws-ticket`（由本波次 `w2-data-pipe` 新增）；
   - `QuoteSocketOptions` 新增可选 `getTicket?: () => Promise<string>`；`realtime.ts` 注入 `getTicket: () => api.wsTicket().then((r) => r.ticket)`，建连时以 `?token=<tk_...>` 发起握手；仅当 `getTicket` 未传入或返回 404 时降级原模式。
2. **修复 Token 过期重连死循环**：
   - `QuoteSocketOptions` 新增 `onAuthFailure?: () => Promise<string | null>`；连续 2 次在 2s 内被服务端关闭（或收到 `401`/`error` 认证帧）时触发刷新 token/重新换票，若刷新失败则停止死循环并切到 `auth_expired` 状态提示重新登录。
3. **补齐 Pong 超时判活（检测半开僵尸连接）**：
   - 记录 `lastRecvAt = Date.now()`（任何合法服务端帧含 `pong`/`quote`/`kline`/`alert`/`sys` 均刷新）；
   - 心跳检查若 `Date.now() - lastRecvAt > HEARTBEAT_MS * 2.5`，判定半开连接并主动 `ws.close()` 触发重连。
4. **微任务合并 `sub`/`unsub` + 去重有界 `ackQueue` + 处理 `error` 帧**：
   - `subscribe()`/`unsubscribe()` 改为 50ms debounce/批量合帧发送，防止页面同时挂载多个组件触发服务端 `20 frames/s` 限速踢人；
   - `ackQueue` 改为基于 `Set<string>` 去重且上限 500 条；`close()` 不清空未发出的待确认 ACK（除非显式 `logout`/`reset`）；
   - `handleMessage` 处理 `type === "error"` 帧并回调 `onError`（不再静默丢弃）。

### Task W2-C-2：修复 `ScreenerPage`、`ConditionBuilder` 与 `HooksPage`
1. **`apps/pc-web/src/features/screener/ui/screener-page.tsx`**：
   - `sendChat` 入口增加 `if (chat.isPending) return;`，请求进行中禁用发送按钮与快捷追问 Tag，杜绝并发多轮追问乱序覆盖；
   - 补全已激活过滤条件 Tag 展示与删除：`pe_min`、`market_cap_min`、`pb_max`、`vol_ratio_min` 等全量 `ScreenFilters` 字段（抽共用工具函数供 `HooksPage` 复用）；
   - `onSaveRadar` 统一以当前编辑器内最新校验通过的 `cond` 与 `filters` 保存（不再混用旧 `result.condition` 与新 `filters`）。
2. **`apps/pc-web/src/features/screener/ui/condition-builder.tsx`**：
   - `enum` 类型下拉值统一用 `String(v)` 双向映射（`NEW_HIGH.period` 提交时按 schema 转回整数 `20`/`60`），修复回显空白；
   - `CONSEC_UP.days` 的 `InputNumber` 加 `precision={0}`、`min={2}`、`max={20}`；`PCT_CHANGE.threshold` 加 `min={-100}`、`max={100}`。
3. **`apps/pc-web/src/features/hooks/ui/hooks-page.tsx` 与 `api/hooks.ts`**：
   - `imForm` 从 `GET /api/v1/me/plan` 回填已有 `channelDefault` 及绑定状态，未修改字段传 `undefined`（不发送给后端覆盖），明确区分“不修改”与“清空”；
   - `pushForm` 增加 `useEffect` 监听 `cfg` 变更同步表单值，且校验 `hookUrl` 必须以 `https://` 开头；
   - `useRunRadar` `onSuccess` 同时 `invalidateQueries` 刷新对应雷达的 `radarLogs(id)`；
   - 复用全量 `ScreenFilters` 展示工具函数，避免隐藏过滤项。

### W2-C 验收命令
```bash
npm run check && npm run typecheck && npm test
```

---

## §W2-D：`w2-ops-cron`（K8s 定时任务 + Lite 模式 + Wave 0 抽检微瑕收口）

### Owned Files（仅允许修改以下路径）
- `deploy/k8s/30-jobs/**`
- `deploy/docker-compose.lite.yml`
- 新建：`deploy/clickhouse/lite-config.xml`
- `deploy/LITE-单机轻量部署指南.md`
- `bench/tick-source/internal/config/config.go`、`bench/tick-source/cmd/tick-source/main.go`
- `services/hq-gateway/internal/source/eastmoney/client.go`、`services/hq-gateway/internal/source/eastmoney/client_test.go`
- `deploy/docker-compose.yml`
- `deploy/apisix/apisix.yaml`、`deploy/k8s/50-edge/apisix-routes.yaml`

---

### Task W2-D-1：补齐 K8s 选股宽表每日调度 CronJob
- 参考 `deploy/k8s/30-jobs/kline-reconcile.yaml` 与 `kustomization.yaml` 的 `configMapGenerator` 挂载模式（并配置 `securityContext`：`runAsNonRoot: true`, `allowPrivilegeEscalation: false`, `capabilities.drop: [ALL]` 与 `resources.requests/limits`），新增：
  1. `deploy/k8s/30-jobs/sync-symbol-meta.yaml`：每个工作日盘前/收盘后运行 `python /app/scripts/sync_symbol_meta.py`（schedule `"30 8,15 * * 1-5"`, `timeZone: Asia/Shanghai`；注意 `sync_symbol_meta.py` 依赖 `psycopg`/`httpx`，镜像使用与 `ai-query` 同源的带依赖 Python 镜像如 `hqpush/ai-query:0.2.0`，非裸 `python:3.12-slim`）；
  2. `deploy/k8s/30-jobs/compute-daily-indicators.yaml`：每个工作日收盘后运行 `python /app/scripts/compute_daily_indicators.py --days 2`（schedule `"45 15 * * 1-5"`, `timeZone: Asia/Shanghai`，同上镜像）；
- 在 `deploy/k8s/30-jobs/kustomization.yaml` 的 `resources` 中加入这两个 YAML，并在 `configMapGenerator` 新增 `screener-sync-scripts`（包含 `../../../scripts/backfill/netguard.py`、`../../../scripts/backfill/sync_symbol_meta.py`、`../../../scripts/daily/compute_daily_indicators.py`）。

### Task W2-D-2：修复 `deploy/docker-compose.lite.yml` ClickHouse 512m OOM 与快照数据说明
- 新增 `deploy/clickhouse/lite-config.xml` 限制 ClickHouse 单机内存（`max_server_memory_usage_to_ram_ratio = 0.6`、`background_pool_size = 2`、`max_concurrent_queries = 16`、`mark_cache_size = 67108864`）并挂载到 `docker-compose.lite.yml` 的 ClickHouse 容器；
- 将 `docker-compose.lite.yml` 暴露端口绑定到 `127.0.0.1:`；
- 在 `deploy/LITE-单机轻量部署指南.md` 明确说明 Lite 模式关闭 Kafka/`ingest-worker` 后如何运行快照/元数据与日频指标同步命令以驱动 AI 选股宽表。

### Task W2-D-3：收口 Wave 0 抽检发现的 3 处细节瑕疵
1. **修复东财主域探活失败未重置计时器**（`services/hq-gateway/internal/source/eastmoney/client.go:227-240`）：
   - 当备源满 5 分钟探活 `hosts[0]` 失败时（非 `context.Canceled`/`DeadlineExceeded`），必须刷新 `c.fallbackSince.Store(c.nowTime().UnixNano())`，避免 5 分钟后每次拉取都重复撞挂掉的主域多等 4s 超时；
   - 在 `client_test.go` 新增测试：模拟主域持续失败、推进时钟 5m01s 探活失败后，紧接着推进 10s 再次请求，断言不再尝试主域（仅直连备源），再推进 5m01s 才再次探活主域。
2. **修复 `bench/tick-source` 未带 `X-Internal-Token` 导致被 401 拒绝**（`bench/tick-source/internal/config/config.go`、`bench/tick-source/cmd/tick-source/main.go:64-78`）：
   - `Config` 新增 `InternalToken string`（环境变量 `TICK_SOURCE_INTERNAL_TOKEN`，默认 `"dev-internal-token"`）；
   - `flush()` 改用 `http.NewRequest(http.MethodPost, url, bytes.NewReader(body))`，设置 `Content-Type: application/json` 与 `X-Internal-Token: cfg.InternalToken`；检查 `resp.StatusCode < 200 || resp.StatusCode >= 300` 时打错误日志且不累加 `sent`。
3. **补齐三处运维与网关联动边角**：
   - `deploy/docker-compose.yml`：`flink-jobmanager` 的 `"23030:9250"` 改为 `"127.0.0.1:23030:9250"`；
   - `deploy/apisix/apisix.yaml` 与 `deploy/k8s/50-edge/apisix-routes.yaml`：Lua 拦截非 `access` token 返回 401 前补上 `ngx.header["Content-Type"] = "application/json"`；
   - **修复 APISIX `/ws` 路由与一次性 `tk_` 票据冲突**：当前 `apisix.yaml` 与 K8s `apisix-routes.yaml` 的 `/ws` 路由挂了 `jwt-auth`，会直接以 401 拦截前端/开放平台换取的 `?token=tk_...` 一次性票据！由于 `ws-gateway` 自身已完整实现 `TicketAuth(GETDEL) → JWTAuth(HS256+exp+typ=access)` 双重鉴权，**从 `/ws` 路由移除 `jwt-auth` 插件（保留 `limit-conn` / `limit-req` 边缘防刷）**，并在注释中写明“WS 握手同时支持一次性 `tk_` 票据与 JWT，鉴权统一收口在 `ws-gateway`”。

### W2-D 验收命令
```bash
go vet ./services/hq-gateway/... ./bench/tick-source/...
go test -race ./services/hq-gateway/... ./bench/tick-source/...
python3 scripts/security/check-k8s-hardening.py
python3 scripts/migrate/verify_migrations.py
python3 -c "import yaml; yaml.safe_load(open('deploy/apisix/apisix.yaml')); list(yaml.safe_load_all(open('deploy/k8s/50-edge/apisix-routes.yaml'))); print('YAML OK')"
```

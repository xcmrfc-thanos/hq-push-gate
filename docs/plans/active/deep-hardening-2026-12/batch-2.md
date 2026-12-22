# Batch 2 任务书（12 路并行 · 下游 Go / `biz-service` 四子域 / PC 三切片 / H5 两切片 / CI 发版）

> **执行时机**：仅在 Batch 1 全部 12 路合入 `master` 且 Gate 1 全绿后启动！
> **先读**：[SPEC.md](./SPEC.md) §1（硬红线）。**只读你自己的章节**，严禁修改 `Owned Files` 白名单以外的文件！

---

## §B2-13：`b2-notify`（根除重试死循环、Hooks 防重放、原子收件箱、停机排空与 IM/SMS 安全）
- **Owned Files**：`services/notify/**`
- **必改项**：
  1. **[Critical] 根除 `notify_retry` 无限 0 退避死循环**：`cmd/notify/main.go` `publishRetry()` 复制 `m.Headers` 时先**过滤移除旧的 `x-retry-count` 和 `x-retry-at`**，再追加新值；同时将 `retryCount()` 与 `waitRetryAt()` 改为取最后一条匹配项作双重兜底；
  2. **可靠 DLQ 与消费退避**：`cmd/notify/main.go` 所有死信写入改调 `writer.DeadLetterWithErr(...)`（失败时**不提交**源 offset 并退避重试）；`alert_event` 与 `notify_retry` 的 `FetchMessage` 非取消错误增加指数退避（200ms→5s）防止 Kafka 故障时 100% CPU 空转；
  3. **优雅停机防丢消息**：`cmd/notify/main.go` 用 `sync.WaitGroup` 等待两个 Kafka 消费者退出；`internal/application/dispatcher.go` 停机时使用有界宽限上下文（如 5s）排空 `d.queue` 残留任务后再关闭 PG/Redis/Kafka；
  4. **修复 `/internal/hooks/*` 安全与版本问题**：
     - `internal/transport/hooks.go`：移除公网入口的 `X-Internal-Token` 明文 `==` 回退，统一使用专用 `hookSecret` 的 `subtle.ConstantTimeCompare` 校验，并新增 `X-Hook-Timestamp`（±300s 窗口）+ `X-Hook-Nonce`（Redis `SET NX EX 600` 防重放，对无 Redis 单测模式提供内存防重放）；
     - `internal/repository/pg_store.go`：`unsubscribeByEmail` 更新 `alert_rule` 时同步 `SET status = 0, version = version + 1` 并用 `RETURNING` 返回新版本给 `rule_bcast`，消除 Flink 版本撞车；
  5. **修复 `InboxService` 重试丢外发通知与 `once=true` 失效**：`internal/application/inbox.go` 与 `internal/repository/adapters.go`：将 `RuleByID` 返回值补齐 `Once` 消除重复查询；确保 `DisableOnceRule` 与 `InsertAlertRecords` 在同一事务中或幂等补偿执行，避免瞬时错误重试后因 `inserted == 0` 永久丢失外发通道通知；
  6. **IM/SMS 安全与连接池泄漏修复**：
     - `internal/application/dispatcher.go` & `internal/channel/im.go`：传递结构化 `IMTarget{URL, Secret, Keyword}` 替代 `url + "|" + secret` 字符串拼接，彻底消除含 `|` 的密钥明文广播进群聊；
     - `dispatcher.go` 复用单例 `wecom` `IMSender` 替代每次告警 `NewIMSender("wecom")` 泄漏 `http.Client`；
     - `internal/channel/sms.go` 改用 `secretx.SafeHTTPClient(10 * time.Second)`，`internal/transport/admin.go` 配置 SMS `endpoint` 时增加 `secretx.ValidateBaseURL` 校验；
  7. 补齐上述全部回归单测（特别含 `publishRetry` 多次重试最终准确入 DLQ 测试）。
- **验收**：`go test -race ./services/notify/...`

---

## §B2-14：`b2-ingest-worker`（可靠 DLQ、消费退避、Doris 懒重连与 UTC 修复）
- **Owned Files**：`services/ingest-worker/**`
- **必改项**：
  1. `cmd/ingest-worker/main.go`：`handlePoisonMessage` 改用 `writer.DeadLetterWithErr(...)`，失败时不提交源 offset；3 个消费循环（tick / kline / alert）`FetchMessage` 异常增加日志与退避（200ms→5s）防止 CPU 100% 空转；Admin HTTP 监听失败时调用 `stop()` 触发整体优雅退出；补齐 `snapshot_kline` 与 `alert_event` 归档的 Prometheus 消费/写入计数指标；
  2. `internal/repository/clickhouse_store.go` & `doris_store.go`：`Ping` 失败时显式 `Close()` 防止连接泄漏；Doris 参照 `ckHolder` 改为懒重连（冷启动不可达不再永久禁用 alert 归档）；`doris_store.go:67` 将 `trigger_at` 改为 `time.UnixMilli(r.TriggerTS).UTC().Format(time.DateTime)`；
  3. 补齐单测。
- **验收**：`go test -race ./services/ingest-worker/...`

---

## §B2-15：`b2-biz-auth-privacy`（注销拆事务防脑裂、Token 禁用校验、Proxy 状态码与 Turnstile IP）
- **Owned Files**：
  - `services/biz-service/src/main/java/com/hqpush/biz/application/{AuthService,TokenService,PrivacyService,AlertProxyService,TurnstileCaptchaVerifier,JwtKeyRing}.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/interfaces/{AuthController,MeController,AlertsController}.java`
  - 对应测试：`{AuthServiceTest,TokenServiceTest,PrivacyServiceTest,AlertProxyServiceTest,TurnstileCaptchaVerifierTest,JwtKeyRingTest,AuthControllerTest,MeControllerTest}.java`
- **必改项**（**向后兼容红线**：`AuthController.currentUid(String)` 保留不删，可标 `@Deprecated`，避免同批兄弟切片编译冲突！）：
  1. **修复 `PrivacyService.deleteAccount()` 跨服务长事务脑裂 [Critical]**：
     - 严禁在 `@Transactional` 内同步调远端 `notify` HTTP；先在本地短事务内完成 `alert_rule` 停用（`outbox_event` 写入使用 `ON CONFLICT (event_key) DO NOTHING` 防 `DuplicateKeyException`）与用户表清理；
     - 在 `TransactionSynchronization.afterCommit` 中异步/补偿调用 `notifyClient.deleteUserData(userId)`（失败记录告警供重试），并同步清理 Redis 残留键 `auth:fail:{username}`、`auth:lock:{username}`、`rl:phone:{phone}:*`；
     - `exportUserData` 为长表查询补安全上限保护；
  2. **`MeController` 安全加固**：`export` 与 `deleteAccount` 接入 `rateLimiter.checkAccountAction(uid)`；`deleteAccount` 支持校验当前密码（提供可选或强制密码校验，兼容既有单测或同步更新 `MeControllerTest`）；`MeController`/`AlertsController` 改用 `@CurrentUserId`；
  3. **`TokenService` 与 `AuthController`**：
     - `TokenService.verify()` 增加检查用户禁用态（或缓存/查库拒绝 `status != 1` 的被封禁用户，若仅 `AuthController` 禁用路径写 `auth:deleted:{uid}` 或 `auth:disabled:{uid}` 亦可 O(1) Redis 拦截）；
     - `AuthController.clientIp()` 在可信代理场景读取真实客户端 IP 传给 `TurnstileCaptchaVerifier`；清理未使用的死字段/异常类（保留 `currentUid`）；
  4. **`AlertProxyService`**：改用 `InternalTokenService` 支持双令牌轮换；将上游 `notify` 4xx/5xx 错误映射为真实 HTTP 状态码返回（不再用 HTTP `200 OK` 包装 `code: 50312`）；
  5. `PrivacyService`、`TurnstileCaptchaVerifier`、`JwtKeyRing` 注入 Spring 容器 `ObjectMapper`（取代 `new ObjectMapper()`，保留无参单测构造兜底）；补单测。
- **验收**：`cd services/biz-service && mvn -q test`

---

## §B2-16：`b2-biz-commerce-admin`（修复免费用户绑 Webhook 丢数据、VipCache 负优化、Admin 强转与 RestClient）
- **Owned Files**：
  - `services/biz-service/src/main/java/com/hqpush/biz/application/{CommerceService,VipCache,AdminService,KlineService,RetentionService}.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/domain/{UserVipMapper,AuditMapper}.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/interfaces/{CommerceController,AdminController}.java`
  - 对应测试：`{CommerceServiceTest,VipCacheTest,KlineServiceTest,RetentionServiceTest,CommerceControllerTest}.java`（可新增 `AdminControllerTest.java`）
- **必改项**：
  1. **[Critical] 修复免费用户 `bindWebhooks()` 静默丢数据**：`CommerceService.bindWebhooks()` 与 `UserVipMapper` 改为 `INSERT INTO user_vip (...) VALUES (...) ON CONFLICT (user_id) DO UPDATE SET ...`，确保尚未开通 VIP 的免费用户绑定钉钉/飞书 Webhook 或默认渠道真实落盘；
  2. **`user_vip` Webhook 凭据加密存储**：钉钉/飞书 Webhook 入库前使用 `SecretBox` 加密，读取时透明兼容密文与历史明文；
  3. **修复 `CommerceService` 缓存与事务 3 个问题**：
     - `planOf()` 命中 Redis `VipCache` 时，将 `channelDefault`/`expireTime` 完整缓存在 Redis 中，避免命中缓存仍回查 PostgreSQL；
     - `grant()` 改为 `TransactionSynchronization.afterCommit` 写 `VipCache`（防回滚写脏缓存），且 `upsert` 时保留用户已配置的 `channel_default`（仅在为空时默认 `"email"`）；
     - `expireOverdue()` 在 `UserVipMapper.findExpired` 加 `LIMIT 200` 分批处理，每条在独立短事务中更新；
  4. **`CommerceController` & `AdminController` & `AdminService`**：
     - `CommerceController` 解析 `expireTime` 同时兼容毫秒时间戳（`Long`）与 Jackson 3 ISO-8601 字符串（`Instant.parse`）；切用 `@CurrentUserId`；
     - `AdminService.ckCount()` 注入复用 `ckRestClient` Bean 与容器 `ObjectMapper`（删除每次请求 `RestClient.create()` 与 `new ObjectMapper()`）；
     - `AdminController` 修复 `(int) (Number)` 不安全强转为 `((Number) ...).intValue()`，4xx/5xx 错误返回对应 `ResponseEntity.status(...)` 而非 `200 OK`；`KlineService` 注入容器 `ObjectMapper`；
  5. 补齐对应单测（特别含免费用户首次 `bindWebhooks` 与 `grant` 保留 `channel_default`）。
- **验收**：`cd services/biz-service && mvn -q test`

---

## §B2-17：`b2-biz-rules-openapi`（OpenAPI 防重放与 WS 契约、防 JSON 注入、打通规则多端点）
- **Owned Files**：
  - `services/biz-service/src/main/java/com/hqpush/biz/application/{RuleService,SubscribeService,OpenApiVerifier,DeveloperService,WebhookEndpointService,RuleConditionValidator}.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/domain/{AlertRule,AlertRuleMapper,WebhookEndpointMapper}.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/interfaces/{RulesController,SubscribeController,OpenApiController,DeveloperController,WebhookEndpointController}.java`
  - 对应测试：`{RuleServiceTest,OpenApiVerifierTest,DeveloperServiceTest,WebhookEndpointServiceTest,RuleConditionValidatorTest,OpenApiControllerTest}.java`
- **必改项**（**向后兼容红线**：`AlertRuleMapper` 保留原有 `listByUser(String userId)` 签名，新增带分页重载 `listByUserPaged(userId, limit, offset)` 避免影响 `PrivacyService`）：
  1. **[High] `OpenApiVerifier` 防重放与防 DoS**：将 Nonce TTL 从 `300s` 提升至 `600s`（`>= 2 * TS_WINDOW_MS`）；将 `rateLimit(ak)` 移到 `findByAccessKey` + 签名验证通过**之后**执行；
  2. **[High] 修复 `OpenApiController.wsTicket()` 断链**：返回值 `"ws"` 从 `"/ws?ticket=<ticket>"` 修正为 `"/ws?token=<ticket>"`（与 `ws-gateway` 一致）；移除 `parseJson()` 每次请求 `new ObjectMapper()`；
  3. **[High] 根除 `SubscribeService` JSON 注入与双份实现**：对 `HK`/`US`/`CRYPTO` 全部市场增加严格 `stockCode` 白名单字符正则校验（`^[A-Za-z0-9._-]{1,32}$`）；彻底删除 `SubscribeService` 手工字符串拼 JSON 的 `outbox()`/`outboxDelete()`，改用 Jackson `ObjectMapper` 构造；统一复用 `RuleService` 规则写入与配额校验，移除 `SubscribeController` 重复的事务外预检与 `SubscribeService` 死方法；
  4. **打通 `alert_rule.endpoint_ids_json` 与 `wecom`**：`AlertRule` 与 `AlertRuleMapper` 读写 `endpoint_ids_json`；`RuleService` / `SubscribeService` 校验并保存规则级多端点 ID 列表，`normalizeChannelPrefer` 补齐 `"wecom"` 且对非法渠道抛 400；
  5. **端点与控制器加固**：`WebhookEndpointController` 和 `DeveloperController` 的 `/test` 接入 `rateLimiter.checkAccountAction(uid)`，4xx/5xx 返回真实 HTTP 状态码而非 `200 OK`；`WebhookEndpointService.update` 支持显式 `clearSecret=true` 清除密钥；`WebhookEndpointMapper.update`/`delete` SQL 补 `AND user_id = #{userId}`；各 Controller 切用 `@CurrentUserId` 与注入容器 `ObjectMapper`；
  6. 补齐全部单测。
- **验收**：`cd services/biz-service && mvn -q test`

---

## §B2-18：`b2-biz-radar-refactor`（拆分 692 行 `StrategyRadarService` 上帝类 + 消 N+1 与配额竞态）
- **Owned Files**：
  - `services/biz-service/src/main/java/com/hqpush/biz/application/StrategyRadarService.java`
  - 新建包目录：`services/biz-service/src/main/java/com/hqpush/biz/application/radar/**`
  - `services/biz-service/src/main/java/com/hqpush/biz/domain/StrategyRadarMapper.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/interfaces/RadarController.java`
  - `services/biz-service/src/test/java/com/hqpush/biz/application/StrategyRadarServiceTest.java`（及新增子组件单测）
- **必改项**：
  1. **设计模式拆分（终结 692 行上帝类）**：在 `application/radar/` 下拆出 4 个单一职责组件（保持 `StrategyRadarService` 作为干净的 Application Facade 与原公开方法兼容）：
     - `MarketCalendar`：统一管理多市场交易时段判定，消除 Java 与 SQL 双份复制；
     - `RadarCooldownStore`：改用 Redis `multiGet` / Pipeline 批量查/写冷却（彻底消除 100 次串行 RTT N+1，PG 降级路径改单条批量查询）；**仅在派发成功后**写入冷却，同时为 `radar_exit` 补齐冷却防边界抖动刷屏；
     - `AiScreenerClient`：封装调用 `ai-query` `/api/v1/ai/screen` 并透传 `X-Trace-Id`；
     - `RadarDispatcher`：负责多端点派发与触发日志落库（全部派发失败时不覆盖 `last_hits_json`，避免漏推）；
  2. **并发、安全与功能补齐**：
     - `create()` 加 `@Transactional` + `lockUser(userId)` 消除 20 条上限竞态；校验条件/筛选 JSON 合法性与 `endpointIds` UUID 格式；
     - 新增 `PUT /api/v1/radars/{id}` 编辑策略雷达接口；
     - `StrategyRadarMapper.updateStatus`/`delete` SQL 补 `AND user_id = #{userId}`；`listLogs` 支持分页参数；
     - `radarPool` 线程池加 `@PreDestroy` 优雅 `shutdown()` + `awaitTermination`；`RadarController` 切用 `@CurrentUserId` 与容器 `ObjectMapper`；
  3. 补齐子组件与 Facade 单测。
- **验收**：`cd services/biz-service && mvn -q test`

---

## §B2-19：`b2-pc-auth-account`（PC 接 Turnstile、登出吊销、个人中心与 RUM 复用）
- **Owned Files**：
  - `web/apps/pc-web/src/features/session/**`
  - `web/apps/pc-web/src/features/preferences/**`
  - `web/apps/pc-web/src/app/layout/**`
  - `web/apps/pc-web/src/app/router/**`
  - `web/apps/pc-web/src/shared/api/**`
  - `web/apps/pc-web/src/rum.ts`
- **必改项**：
  1. **[Critical] 登录/注册接入 Turnstile**：当配置 `VITE_TURNSTILE_SITE_KEY` 时在 `login-page.tsx` 渲染 Cloudflare Turnstile 组件并将获取的 `captchaToken` 传给 `api.login`/`api.register`（开发无 key 时不阻断本机登录）；
  2. **[High] 登出调用服务端吊销**：`console-layout.tsx` 登出先调 `api.logout().catch(() => {})` 再清理本地 session 与 `queryClient`；
  3. **补齐个人中心页面/路由（`/account`）**：展示当前套餐配额与到期时间，支持绑定/更新邮箱（`bindEmail`）、手机号（`bindPhone`）、GDPR 一键导出个人数据（`exportMyData` 下载 JSON）与二次确认注销账号（`deleteAccount`）；
  4. **消除重复**：`rum.ts` 改为直接调用 `@hq/web-core` 抽取的共用 RUM 模块；`shared/api/index.ts` 将 `wsUrl()` 改为运行时懒读取 `location`；
  5. 保持 `biome ci` + `tsc` + `vitest` + `build:pc` 全绿。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:pc`

---

## §B2-20：`b2-pc-screener-market`（PC 选股/行情/K线契约修复与多周期）
- **Owned Files**：`web/apps/pc-web/src/features/{screener,market,chart}/**`
- **必改项**：
  1. `screener/ui/screener-page.tsx`：创建策略雷达的端点多选框过滤掉 `ep.enabled === false` 的已禁用端点（防选中必报 400）；移除硬编码文案 `"仅在 A 股交易时段自动扫描"`，按当前选中市场动态展示提示；
  2. `market/ui/market-page.tsx`：为 `A_SHARE` / `HK` / `US` / `CRYPTO` 分别配置对应市场的合法示例标的（不再把 `600000` 拼成 `HK:600000`）；接入 `api.searchQuotes()` 真实搜索框按代码/名称添加自选或跳转行情；
  3. `chart/ui/chart-page.tsx`：新增周期切换器（`1m` / `5m` / `15m` / `30m` / `60m` / `1d`），替换写死的 `1m`。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:pc`

---

## §B2-21：`b2-pc-rules-hooks`（PC 规则编辑/全条件创建 + Hooks 页面 5 处修复）
- **Owned Files**：`web/apps/pc-web/src/features/{rules,hooks,alerts}/**`
- **必改项**：
  1. `rules/`：`RulesPage` 支持自由输入/搜索股票代码（不限于 10 只演示股）、支持点击编辑既有规则（调用 `api.updateRule`）、创建/编辑表单补齐全部条件类型（`VOLUME </>`、`AMOUNT >`、`PCT_RANGE`、`PCT_CHANGE direction`、`COMPOSITE`）与规则绑定多端点选择、表格开启合理分页；
  2. `hooks/ui/hooks-page.tsx`：
     - `OpenPlatformTab` 仅在明确 `ApiError(code === 40401)` 时展示“未开通 AK/SK”，对 5xx/网络错误展示真实错误重试态；
     - 渠道默认项在 `plan.allowSms === true` 时补齐 `"sms"` 选项；
     - `MultiEndpointsTab` 编辑端点时支持“清除密钥”勾选框（透传 `clearSecret: true`）；
     - `RadarsTab` 展示雷达已绑定的多端点标签并支持编辑雷达弹窗（调用 `api.updateRadar`）；
     - `RadarLogsDrawer` 渲染展示 `RadarTriggerLog.symbolsJson` 具体命中标的列表（不再只显示 `hitCount`）。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:pc`

---

## §B2-22：`b2-h5-auth-screener`（H5 Turnstile、多轮对话选股与 RUM 复用）
- **Owned Files**：
  - `web/apps/h5/src/features/session/**`
  - `web/apps/h5/src/features/screener/**`
  - `web/apps/h5/src/shared/api/**`
  - `web/apps/h5/src/rum.ts`
- **必改项**：
  1. **[Critical] H5 登录/注册接入 Turnstile**：同 PC，配置 `VITE_TURNSTILE_SITE_KEY` 时渲染组件并传递 `captchaToken`；
  2. **升级 H5 选股页**：改走 `api.aiChat()` 支持多轮追问、市场切换（`A_SHARE`/`HK`/`US`/`CRYPTO`）、筛选器与客观盘面总结；对日频指标结果提供一键「保存为策略雷达」弹窗（调用 `api.createRadar`），彻底消除原来点击“订阅”走死胡同的断层；
  3. **消除重复**：`rum.ts` 复用 `@hq/web-core` 共用模块，`shared/api/index.ts` 改懒读取 `location`。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:h5`

---

## §B2-23：`b2-h5-tabs-parity`（H5 登出吊销、规则管理页、K线入口与 WS 状态条）
- **Owned Files**：
  - `web/apps/h5/src/app/{layout,router,pages}/**`
  - `web/apps/h5/src/features/{quotes,alerts}/**`
  - 新增：`web/apps/h5/src/features/rules/**`
- **必改项**：
  1. `tab-layout.tsx`：登出时先调用 `api.logout().catch(() => {})` 再清空本地 session；顶部渲染轻量 WS 连接状态条，在 `auth_expired` 时弹出明确的重登引导；
  2. 新增 `features/rules/`（H5 规则管理页，支持查看已建规则列表、启停开关、删除），并在 `route-manifest.tsx` & 底部 Tab 接入；
  3. 行情卡片点击支持进入轻量 K 线查看（多周期切换），修复 H5 仅有 3 个孤岛 Tab 的功能断层。
- **验收**：`cd web && npm run check && npm run typecheck && npm test && npm run build:h5`

---

## §B2-24：`b2-ci-release-docs`（纳管 `flink.Dockerfile`、刷新全仓 Digest、文档清理与发版收口）
- **Owned Files**：
  - `.github/workflows/ci.yml`
  - `.github/workflows/release.yml`
  - `scripts/security/verify-pins.sh`
  - `deploy/docker/flink.Dockerfile`（仅刷新 digest，若 Batch 1 未刷新）
  - `deploy/docker/go.Dockerfile`（仅刷新 digest，若 Batch 1 未刷新）
  - `docs/ops/security/supply-chain.md`
  - `docs/product/14-AI选股与Hooks订阅核心演进方案.md`
  - `CHANGELOG.md`
  - `docs/README.md`
- **必改项**：
  1. **补齐 `flink-jobs` 镜像发版与校验闭环**：
     - `scripts/security/verify-pins.sh`：将 `deploy/docker/flink.Dockerfile` 纳入全仓 8 个生产 Dockerfile 校验清单；若宿主机有 Docker 则执行 `bash scripts/security/verify-pins.sh --update && bash scripts/security/verify-pins.sh`；
     - `.github/workflows/release.yml`：在 `build-images` 矩阵新增 `flink-jobs`（`dockerfile: deploy/docker/flink.Dockerfile`，先在 `services/flink` 执行 `mvn -q -DskipTests package`）；
  2. **CI 安全门禁检查**：核查 `.github/workflows/ci.yml` 与 `release.yml` YAML 合法性；
  3. **文档微清理**：
     - 删除 `docs/ops/security/supply-chain.md` 末尾残留的旧 `### Gitee Go` 小节，同步 8 个 Dockerfile 清单；
     - 修复 `docs/product/14-AI选股与Hooks订阅核心演进方案.md` §6 中指向旧路径的相对链接（改为 `../architecture/...`、`../plans/archive/...`）；
     - 将本轮深审加固与全栈升级汇总整理进 `CHANGELOG.md` 的 `[Unreleased]` 清晰分类段。
- **验收**：`bash scripts/security/verify-pins.sh` + YAML 校验通过。

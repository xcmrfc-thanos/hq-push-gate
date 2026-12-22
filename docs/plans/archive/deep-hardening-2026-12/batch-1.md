# Batch 1 任务书（12 路并行 · 底座包 / 独立服务 / 流计算 / AI / 部署 / 前端包与管理台）

> **先读**：[SPEC.md](./SPEC.md) §1（硬红线）。**只读你自己的章节**，严禁修改 `Owned Files` 白名单以外的文件！

---

## §B1-01：`b1-go-pkgs-sec`（SSRF IPv6 过渡段加固 + `resilience.Call` Panic 防崩）
- **Owned Files**：`packages/secretx/**`, `packages/resilience/**`
- **必改项**：
  1. `packages/secretx/secretx.go`：
     - `IsPublicIP()` 拦截全部 IPv6 过渡/内嵌 IPv4 地址段：NAT64（`64:ff9b::/96`、`64:ff9b:1::/48`）、6to4（`2002::/16`）、Teredo（`2001::/32`）、IPv4-compatible（`::/96`，如 `::127.0.0.1`、`::169.254.169.254`）、SIIT（`::ffff:0:0:0/96`）；
     - `ValidateBaseURL()` 在 `net.ParseIP()` 前先剥离 IPv6 `%zone`（如 `fe80::1%eth0`）并拒绝任何携带 zone-id 的 host；
     - 保持现有公开函数签名不变，补全上述绕过用例单测。
  2. `packages/resilience/resilience.go`：
     - `Call()` 中 `timeout > 0` 启动的子 goroutine 增加 `defer func() { if r := recover(); r != nil { done <- fmt.Errorf("resilience panic: %v", r) } }()`，防止业务 panic 绕过 `gin.Recovery()` 炸毁进程；
     - `timeout <= 0` 路径使用 `defer` 确保 `StateHalfOpen` 下发生 panic 时也正确递减 `halfOpenFlight` 并记录失败，不把熔断器永久锁死在半开态；补单测。
- **验收**：`go test -race ./packages/secretx/... ./packages/resilience/...`

---

## §B1-02：`b1-go-pkgs-obs`（`kafkax` 可靠 DLQ + OTel Trace 兜底 + `obs` 修复）
- **Owned Files**：`packages/kafkax/**`, `packages/obs/**`
- **必改项**：
  1. `packages/kafkax/kafkax.go`：
     - 新增 `DeadLetterWithErr(ctx context.Context, srcTopic string, key, payload []byte, reason string) error`（将 `PublishRaw` 失败真实返回给调用方，供 Batch 2 `notify`/`ingest-worker` 拒绝提交 offset）；保留既有 `DeadLetter(...)` 包装调用不破坏 Batch 1 编译；
     - `traceHeaders(ctx)` 在 `obs.TraceFromCtx(ctx) == ""` 时，若当前 `trace.SpanContextFromContext(ctx).IsValid()` 则兜底从 OTel SpanContext 提取 `trace_id` 与 `traceparent` 写入 Kafka Header。
  2. `packages/obs/tracing.go`：
     - 不再静默吞掉 `otlptracegrpc.New` / `otlptracehttp.New` 初始化错误（至少结构化日志告警）；
     - `traceparent` flags 使用 `sc.TraceFlags().String()`（不再硬编码 `"-01"`）；HTTP span 名优先使用路由模板（如 `c.FullPath()`）避免高基数。
  3. 补齐对应单测。
- **验收**：`go test -race ./packages/kafkax/... ./packages/obs/...`

---

## §B1-03：`b1-hq-gateway`（主动行情源全链路 Trace + 输入边界防 Panic/死循环）
- **Owned Files**：`services/hq-gateway/**`
- **必改项**：
  1. `internal/source/eastmoney/poller.go` 与 `internal/source/sim/sim.go`：每批次抓取/生成行情前调用 `ctx, tid := obs.EnsureTrace(ctx)` 并给 `Tick.TraceId` 赋值，打通主动源到 Kafka/Flink/WS 的全链路 Trace；
  2. `internal/transport/http.go` & `internal/application/ingest.go`：`POST /ingest/ticks` 校验切片元素非 `nil`（防止 JSON `[null]` 触发空指针 panic 返回 500，应返回 400）；
  3. `internal/source/sim/sim.go`：当 `rate == 0` 时真正暂停发包（不再强行 clamp 为 `emit=1` 产生 10/s 流量），支持 `rate` 在 `(0, 10)` 按比例节流，并防止 `count <= 0` 时 `rng.Intn(0)` panic；
  4. `internal/source/eastmoney/poller.go`：防御 `maxBatch <= 0` 时默认回退安全批大小（防止 `for i := 0; i < len; i += maxBatch` 死循环）；
  5. 补齐单测。
- **验收**：`go test -race ./services/hq-gateway/...`

---

## §B1-04：`b1-quote-push`（修复路由错误静默丢 K 线 + `/readyz` 超时保护）
- **Owned Files**：`services/quote-push/**`
- **必改项**：
  1. `internal/application/router.go` & `cmd/quote-push/main.go`：
     - `Router.Resolve` 当 `gatewaySlots(ctx, gw)` 返回 Redis 错误时不再 `continue` 吞错返回 `err == nil`，应向上透传错误（或在部分网关失败时显式返回错误计数/error），使 `snapshot_kline` 消费循环触发重试而非静默丢弃并提交 Kafka offset；
     - 补齐 Prometheus 路由失败/推送队列深度指标；
  2. `cmd/quote-push/main.go`：`/readyz` 中 `rdb.Ping` 使用 `context.WithTimeout(r.Context(), 2*time.Second)`，禁止传无超时的 `context.Background()`；
  3. 补齐 `Router.Resolve` 错误透传单测。
- **验收**：`go test -race ./services/quote-push/...`

---

## §B1-05：`b1-ws-gateway`（优雅停机、租约自愈、票据防误烧、SubIndex 竞态修复）
- **Owned Files**：`services/ws-gateway/**`
- **必改项**：
  1. `cmd/ws-gateway/main.go`：用 `sync.WaitGroup` 追踪所有 Hijack 后的 WS `serveConn` 连接，优雅停机时主动发送 WS Close 帧并等待所有活跃连接在 `DrainGrace` 内完成清理（`Unsubscribe`）后再关闭 Redis 客户端；`/readyz` Redis Ping 加 2s 超时；
  2. `internal/application/lease.go`：`LeaseManager` 续租时每次确认 `gwidslots:{gatewayId}` 中包含本槽位（若 Redis 驱逐或首次 `SAdd` 失败可自动自愈重建）；
  3. `internal/transport/ws_server.go` & `internal/repository/redis_ticket.go`：先校验 `Origin` 与原子预占 `reserveUser`（或两阶段校验）再执行 `GETDEL` 消耗一次性 `tk_` 票据，防止 403/429 误烧正常票据；
  4. `internal/application/slot_consumer.go`：检查 `reader.SetOffset(startOffset)` 返回错误（失败重试或报错，禁止 `_ =` 吞错导致回放 1h 旧数据）；
  5. `internal/application/subindex.go` & `ws_server.go`：修复最后订阅者断开与新订阅者并发时的 `Subscribe`/`Unsubscribe` 乱序竞态；用户最后一个连接断开时清理 `conn:{uid}` 映射，并在 `Touch` 心跳时对活跃 symbol 自愈写回 `gwsubs:{gatewayId}`；
  6. `internal/application/ack_forwarder.go`：`post` 转发 `/internal/alerts/ack` 时注入 `X-Trace-Id` / `traceparent`；
  7. 补齐对应并发/回归单测。
- **验收**：`go test -race ./services/ws-gateway/...`

---

## §B1-06：`b1-outbox-rum`（Outbox 停机回写/熔断不烧重试/K2 防僵尸 + RUM 接入 OTel）
- **Owned Files**：`services/outbox-publisher/**`, `services/rum-collector/**`
- **必改项**：
  1. `services/outbox-publisher/cmd/outbox-publisher/main.go`：
     - `MarkPublished`/`MarkFailed`/`MarkDead` 改用 `context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)`，防止 `SIGTERM` 刚发布完 Kafka 就因 ctx 取消卡死 `PROCESSING` 60s；
     - 当 `kafkaBreaker` 处于开路 `ErrOpen` 时，将行释放回 `PENDING` 并延迟调度，**不递增 `retry_count`**（避免 16 分钟 Kafka 维护就把规则变更永久打成 `FAILED`）；
     - `buildRuleMsg` 遇到 K2 降级 `DELETE` 且 `market == ""` 或 `symbol == ""` 时，标记错误/告警而非发空 symbol 到 Flink `"A_SHARE:"` 键产生僵尸规则；
  2. `services/rum-collector/cmd/rum-collector/main.go` & `internal/transport/http.go`：接入 `obs.InitTracing`（含 shutdown）与 `obs.TraceMiddleware`；
  3. 补齐单测。
- **验收**：`go test -race ./services/outbox-publisher/... ./services/rum-collector/...`

---

## §B1-07：`b1-flink`（Flink 2.3.1 五大流计算硬伤彻底修复）
- **Owned Files**：`services/flink/**`
- **必改项**：
  1. **修复过期规则 `onTimer` 永不触发**：`TickRuleJob.java` 中 `rules` 流将 `WatermarkStrategy.noWatermarks()` 改为 `WatermarkStrategy.<RuleMsg>noWatermarks().withIdleness(Duration.ofSeconds(10))`，确保双流算子 Watermark 随 `ticks` 正常推进并按期清理过期规则与 `conditionCache`；
  2. **彻底消除 `KlineJob` Java 21 Kryo 回退 + Tombstone 防护**：
     - `ProtoDeserializer.java`：`getProducedType()` 返回 `ProtoTypeSerializer.typeInformation(type)`（替代 `TypeInformation.of(type)`）；`deserialize()` 对 `record.value() == null` 安全跳过不抛 NPE，对解析失败的畸形消息记录告警日志并递增计数器；
     - `KlineJob.java`：显式传递 `ProtoTypeSerializer.typeInformation(Tick.class)` / `Kline.class`，并补齐 `cpConfig.setTolerableCheckpointFailureNumber(3)`；
  3. **修复多市场交易时段与涨跌停误判**：`RuleConditions.java` 按 `A_SHARE`（09:25-11:35 / 13:00-15:05）、`HK`（09:20-12:00 / 13:00-16:05）、`US`（09:30-16:00 ET）、`CRYPTO`（7×24）分别校验交易时段；`boardLimitPct` 仅对 `A_SHARE` 生效；
  4. **修复脉冲窗口 3 个 Bug**：`RuleMatchFunction.java`：① 当 `ts - refT > winMs * 2`（跨午休/隔夜）时直接重置基准不误报“60s 拉升”；② L167 计算涨跌幅前强制校验 `refP > 0` 杜绝 `NaN`/`Infinity`；③ `direction="both"` 下 `pct < 0` 标题输出 `" 快速跳水"` 而非 `" 快速拉升"`；
  5. **清理打包依赖冲突**：`services/flink/pom.xml` 中 `log4j-*`、`slf4j-api` 设为 `provided`（或确保 test 可用且不打入 uber-jar 污染 Flink 2.3 运行时日志类加载器；注意 `mvn test` 时仍需 SLF4J/Log4j 生效，可用 `provided` 或 `<scope>provided</scope>` 核实 `mvn test` 全绿）；
  6. 补齐上述全部场景的 JUnit 回归测试（含 `onTimer` 过期清理、tombstone、港美股时段、隔夜不误报、`both` 跌势文案）。
- **验收**：`cd services/flink && mvn -q test`

---

## §B1-08：`b1-ai-query`（LLM 故障转移修复 + 吊销校验 + 配额/缓存/SQL 边界加固）
- **Owned Files**：`services/ai-query/**`
- **必改项**：
  1. **修复 LLM 熔断与多渠道故障转移失效**：`app/infrastructure/llm.py` `complete_once()` 捕获 `httpx.HTTPError` 与 `ValueError`/`json.JSONDecodeError` 并统一封装为 `LLMError`，确保 `LLMGateway.complete()` 正常调用 `_penalize()` 触发熔断并切换备用渠道；
  2. **修复 Redis 降级配额内存泄漏**：`app/infrastructure/llm_gateway.py` 中 `Quota._mem` 切换日期或条目超上限（如 10000）时自动清理历史日期键，防止 256Mi 容器 OOM；
  3. **缓存/输入/SQL 加固**：
     - `app/domain/condition.py`：`UnknownResult.explain` 限制最大长度（如 500 字符截断）；`_parse_node()` 校验组元素必须为 `dict`（防 `{"all":[123]}` 触发未捕获 `TypeError` 返回 503，改为 400）；
     - `app/infrastructure/symbol_repo.py`：构造 `ILIKE` 前转义 `%`、`_`、`\` 通配符；
     - `app/infrastructure/clickhouse.py`：`_hit_reason()` 当 `PCT_CHANGE` 且 `direction is None` 时显示 `abs(pct) >= {threshold}%` 而非错误的 `<=`；
  4. **补全鉴权与吊销防线**：
     - `app/infrastructure/trusted_proxy.py`：严格要求 JWT `typ == "access"`（拒绝缺失 `typ` 的 token）；从已解析 JWT 提取 `jti` 与 `uid`，若 Redis 存在 `revoke:access:{jti}` 或 `auth:deleted:{uid}` 则拒绝请求（返回 401）；
     - `app/main.py` `_prod_gate()`：在 `HQ_PROFILE=prod` 下无论是否显式设置 `HQ_CLICKHOUSE_URL` 都禁止默认密码 `"hqpush"`，并要求配置 `HQ_JWT_SECRET`（或 `HQ_JWT_KEYS`）；
  5. 补齐对应 pytest 单测并确保全部绿灯。
- **验收**：`python3 -m pytest services/ai-query/app/tests -q`

---

## §B1-09：`b1-biz-core`（biz-service 底座解耦、Quote 行情修复、搜索实现与 SSRF 加固）
- **Owned Files**：
  - `services/biz-service/src/main/java/com/hqpush/biz/config/**`（可新建配置/解析器类）
  - `services/biz-service/src/main/java/com/hqpush/biz/interfaces/GlobalExceptionHandler.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/application/SafeUrlValidator.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/application/QuoteService.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/interfaces/QuoteController.java`
  - `services/biz-service/src/main/java/com/hqpush/biz/domain/SymbolMetaMapper.java`
  - `services/biz-service/src/test/java/com/hqpush/biz/application/QuoteServiceTest.java`
  - `services/biz-service/src/test/java/com/hqpush/biz/interfaces/QuoteControllerTest.java`
  - 新增测试：`services/biz-service/src/test/java/com/hqpush/biz/application/SafeUrlValidatorTest.java`、`services/biz-service/src/test/java/com/hqpush/biz/config/CurrentUserIdArgumentResolverTest.java`
- **必改项**：
  1. **统一注入体系（为 Batch 2 消除上帝依赖铺路）**：
     - 在 `config/` 新增 `@CurrentUserId` 注解 + `CurrentUserIdArgumentResolver`（实现 `HandlerMethodArgumentResolver`，调用 `TokenService.verify()` 解析 `Authorization: Bearer` 并返回 `String userId`，由 `WebMvcConfigurer` 自动注册），供 Batch 2 全部 9 个 Controller 彻底摆脱注入同级 `AuthController`；
     - 在 `config/` 新增 `Jackson2Config` 暴露统一的 `@Bean ObjectMapper`（`com.fasterxml.jackson.databind.ObjectMapper`），供 Batch 2 消除 11 处散落的 `new ObjectMapper()`；
  2. **修复 `QuoteService.snapshot()` 整批丢行情 [Critical]**：在 `QuoteService.snapshot()` 遍历 Redis 管道返回结果时按索引 `i` 显式写入 `snap.put("symbol", symbols.get(i))`，确保即使部分标的缺失，前端也能准确映射剩余标的；
  3. **实现 `/api/v1/quote/search` 真实检索**：在 `SymbolMetaMapper` 增加按 `code` / `name` 模糊搜索方法（转义 `%`/`_`/`\` 通配符、限制 `LIMIT 20`、可选按 `market` 过滤），在 `QuoteService` / `QuoteController` 接通替换原来的空桩 `List.of()`；
  4. **加固 `SafeUrlValidator.isPublicIpv6()`**：补拦截 NAT64（`64:ff9b::/96`、`64:ff9b:1::/48`）、6to4（`2002::/16`）、Teredo（`2001::/32`）与 IPv4-compatible（`::/96`），并拒绝明显内网敏感端口（如只允许 80/443 或 >= 1024，或拦截已知敏感端口，保持现有合法测试全通过）；
  5. 补齐单测。
- **验收**：`cd services/biz-service && mvn -q test`

---

## §B1-10：`b1-deploy-infra`（补 `flink.Dockerfile`、`tzdata`、`rule_bcast` compact、K8s/APISIX 加固）
- **Owned Files**：
  - `deploy/docker/flink.Dockerfile`（新建）
  - `deploy/docker/go.Dockerfile`
  - `deploy/kafka-init.sh`
  - `scripts/topic-init.sh`
  - `deploy/docker-compose.yml`
  - `deploy/apisix/**`
  - `deploy/k8s/**`
  - `deploy/terraform/README.md`
- **必改项**：
  1. **新建 `deploy/docker/flink.Dockerfile`**：基于 `flink:2.3-java21@sha256:<真实 digest>`（通过 `docker buildx imagetools inspect flink:2.3-java21` 获取真实 64 位 digest；**若当前环境无 Docker 则不要创建未钉 digest 的文件，留给 Batch 2 `b2-ci-release-docs` 在宿主机创建并刷新，避免打挂 Gate 1 `verify-pins.sh`**），将 `services/flink/target/flink-rules-1.0.0.jar` 复制到 `/opt/flink/usrlib/flink-rules-1.0.0.jar`，并将 `/opt/flink/opt/flink-metrics-prometheus-*.jar` 复制到 `/opt/flink/plugins/metrics-prometheus/`；
  2. **修复 `deploy/docker/go.Dockerfile` 缺少 `tzdata`**：在 `alpine:3.23` 运行层 `RUN apk add --no-cache tzdata && adduser -D -u 10001 app`，修复 `notify` 容器内美股夏令时 `America/New_York` 偏移 1 小时；
  3. **`rule_bcast` 启用日志压缩（防冷重启丢规则）**：在 `deploy/kafka-init.sh`、`scripts/topic-init.sh` 和 `deploy/k8s/40-stateful/operators-cr.yaml` 中将 `rule_bcast` 的 `cleanup.policy` 改为 `compact`（移除 3 天 delete 截断）；
  4. **修复 Flink Compose & K8s 配置**：
     - `deploy/k8s/40-stateful/operators-cr.yaml` 中 `tick-rule-job` 与 `kline-job` 两个 CR 补充环境变量 `KAFKA_BROKERS: hq-kafka-bootstrap.ns-infra.svc:9092`；
     - `deploy/docker-compose.yml` 中 `flink-jobmanager`/`flink-taskmanager` 补 `KAFKA_BROKERS: kafka:29092`，并将 TM 指标端口绑定收敛为 `127.0.0.1:23031:9250`；
  5. **收紧 APISIX 与可信代理**：
     - `deploy/apisix/apisix.yaml` 与 `deploy/k8s/50-edge/apisix-routes.yaml`：JWT 校验脚本改为严格 `if obj.typ ~= "access" then return 401 end`（拒绝无 `typ` 令牌）；
     - `deploy/k8s/overlays/prod/patch-ai-trusted-proxies.yaml`：注释与默认值收窄，提示仅配置 APISIX 固定出口 CIDR/IP 而非整个集群 Pod CIDR；
     - 顺手修正 `deploy/terraform/README.md` 与 `deploy/k8s/**` 中残留的 `infra/terraform` 注释路径为 `deploy/terraform`。
- **验收**：`python3 scripts/security/check-k8s-hardening.py` + YAML 校验通过。

---

## §B1-11：`b1-web-pkgs`（前端共享包补全 API、抽共用 RUM、补全错误码与行情对齐）
- **Owned Files**：`web/packages/**`
- **必改项**：
  1. `web/packages/api-client/src/http.ts`（及类型文件）：
     - `login()` / `register()` 新增可选 `captchaToken?: string` 参数（序列化为 `captcha_token`）；
     - 新增 `logout()`（调用 `POST /api/v1/auth/logout`，带当前 Bearer + `refreshToken`）；
     - 新增个人中心 API：`bindEmail(email)`、`bindPhone(phone)`、`exportMyData()`、`deleteAccount(password)`；
     - 新增 `updateRadar(id, body)`（`PUT /api/v1/radars/{id}`）与 `searchQuotes(q, market?)`（`GET /api/v1/quote/search`）；
     - `updateWebhookEndpoint` 支持可选 `clearSecret?: boolean`；
  2. `web/packages/web-core/src/`：
     - 抽取共用 `rum.ts`（接受 `{ appName: "pc-web" | "h5", ... }` 参数），供 Batch 2 消除 PC/H5 279 行逐字复制，并从包入口导出；
     - `errors.ts` 补齐缺失错误码中文映射：`40103`、`40300`、`40301`、`40902`、`42901`、`50300`、`50311`、`50312`；
  3. `web/packages/shared/src/contract.ts`：加固 `snapshotRowsToQuotes()` 对含 `symbol` 字段的行优先按 `symbol` 匹配，同时保留完整向后兼容；
  4. 补齐对应 Vitest 单测。
- **验收**：`cd web && npm run check && npm run typecheck && npm test`

---

## §B1-12：`b1-web-admin`（管理后台 Token 清空、路由持久化、AntD v6 与概览补全）
- **Owned Files**：`web/apps/admin/**`
- **必改项**：
  1. `src/app/token-box.tsx` & `src/shared/api/token.ts`：新增「清空令牌 / 退出」按钮，允许用户从 `localStorage` 彻底清除 `hq-admin-token` 并重置页面查询缓存；
  2. `src/app/app.tsx`：将 `MemoryRouter` 替换为 `BrowserRouter`（刷新不再重置回 `/mail`，支持深链）；将 AntD v6 已废弃的 `<Alert message="..." />` 更新为 `<Alert title="..." />`；
  3. `src/features/commerce/ui/commerce-tab.tsx`：移除后端忽略的冗余字段 `operator: "admin-ui"`；
  4. 给 `ChannelTable`、`LlmTab` 等长列表补齐合理分页，并新增轻量系统指标概览卡片接入 `GET /api/v1/admin/metrics/overview`（兼容接口暂不可用时的降级提示）。
- **验收**：`cd web && npm run check && npm run typecheck && npm run build:admin`

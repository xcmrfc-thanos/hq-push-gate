# Wave 3 任务书：Flink 规模化重构、WS 百万连接优化与全链路测试补全

> **前置条件**：Wave 2 已合入主分支且 Gate 2 全绿。
> **执行顺序**：先并行运行 `w3-flink`（§W3-A）与 `w3-ws-scale`（§W3-B）；两者合入后再运行 `w3-tests`（§W3-C）做跨模块集成回归与最终门禁验收。

---

## §W3-A：`w3-flink`（Flink 百万规则重构 + K 线乱序修复 + 语义对齐）

### Owned Files（仅允许修改以下路径）
- `flink/**`
- `services/biz-service/src/main/java/com/hqpush/biz/application/RuleConditionValidator.java`
- `services/biz-service/src/test/java/com/hqpush/biz/application/RuleConditionValidatorTest.java`
- `services/notify/internal/application/inbox.go`
- `services/notify/internal/repository/pg_store.go`（仅限 `once` 闭环停用方法）

---

### Task W3-A-1：将 `RuleMatchFunction` 从 `BroadcastState` 重构为 `keyBy(market:symbol)` + `KeyedCoProcessFunction`
**根因**：当前 100 万规则全量堆内广播复制到每个 subtask，每次单条变更设 `indexDirty=true` 触发全量重解析 100 万 JSON + 4 次 `applyToKeyedState` 全表扫描，且无 TTL 和 Protobuf 序列化器。
**具体方案**：
1. **`TickRuleJob.java`**：
   - 将 `rules` 流改为 `KeyedStream<RuleMsg, String>`（`keyBy(r -> r.getMarket().name() + ":" + r.getSymbol())`）；
   - 将 `ticks` 流与 `rules` 流通过 `ticks.keyBy(...).connect(rules.keyBy(...)).process(new RuleMatchFunction())` 连接；
   - 统一为 `ticks` 配置 `WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofSeconds(5)).withIdleness(Duration.ofSeconds(15))`；
   - 完善 Checkpoint 配置：`enableCheckpointing(60_000)`、`setCheckpointTimeout(120_000)`、`setMinPauseBetweenCheckpoints(15_000)`、`setTolerableCheckpointFailureNumber(3)`、`setExternalizedCheckpointCleanup(ExternalizedCheckpointCleanup.RETAIN_ON_CANCEL)`；
   - 为 `Tick`/`RuleMsg`/`AlertEvent`/`Kline` 注册轻量自定义 Protobuf `TypeSerializer`（直接基于 `Message.toByteArray()` / `Parser.parseFrom()`，避免退化为 Kryo `FieldSerializer`）。
2. **`RuleMatchFunction.java`**（改为 `extends KeyedCoProcessFunction<String, Tick, RuleMsg, AlertEvent>`）：
   - 按 Key（即单个 `market:symbol`）维护 `MapState<String, RuleMsg> rulesState`（配 `StateTtlConfig` 可选不自动过期，但注册 `expire_at` 定时器自动清理过期规则）；
   - `lastTrigger`、`onceFired`、`spikeRefPrice`、`spikeRefTs` 均绑定到当前 `market:symbol` Key，并配置 `StateTtlConfig`（30 天 TTL + `cleanupInRocksdbCompactFilter(1000)`）；
   - 规则增删改 `processElement2(RuleMsg rule, ...)`:
     - **版本校验**：对 `UPSERT` 和 `DELETE` **均校验** `rule.getVersion() >= cur.getVersion()`（乱序旧消息直接忽略；`DELETE` 后记录短期 tombstone 版本 `deletedVerState` 防旧 `UPSERT` 复活）；
     - 仅 O(1) 清理**当前 symbol 下该 `ruleId`** 的 `lastTrigger`/`onceFired`/`spikeRef*`，彻底移除 `applyToKeyedState` 与全局 `indexDirty`！
     - 为单 symbol 缓存编译好的轻量条件对象（`CompiledRule`），仅在当前 symbol 规则变更时增量更新单条记录。
   - **修正逻辑缺陷**：
     - 将 `withinOverlayLifecycle`（`expire_at` / `session`）与 `cooldownSec` 检查前置到 `window_sec` 脉冲分支之前，消除脉冲规则绕过冷却/静默时段问题；
     - `detail()` 改用 `String.format(Locale.ROOT, ...)` 并输出 `"changeRate"`（百分比数值），打通 `notify` 重大振幅补发短信链路；
     - `MDC.put("trace_id", ...)` 包裹在 `try { ... } finally { MDC.remove("trace_id"); }` 中。

### Task W3-A-2：修复 `KlineWindowFunction` 乱序截断与成交量暴增 Bug
**位置**：`flink/src/main/java/com/hqpush/flink/function/KlineWindowFunction.java`
1. 将单桶 `ValueState<Acc>` 改为按窗口起始时间索引的 `MapState<Long, Acc> windowsState`（正常仅 1–2 个活跃分钟桶）；
2. 收到 Tick 时落入对应 `windowStart = (ts / WINDOW_MS) * WINDOW_MS` 桶并注册事件时间定时器 `ctx.timerService().registerEventTimeTimer(windowStart + WINDOW_MS - 1)`，**不再在收到下一分钟首笔时提前强行闭窗**；仅在 `onTimer` 按 Watermark 闭合发射并清理该桶；
3. `Acc` 增加 `openTs` / `closeTs`：仅当 `ts < acc.openTs` 更新 `open`，`ts >= acc.closeTs` 更新 `close`；
4. 修复累计量差值计算：
   - 维护 `lastTradingDate`（按市场时区转换 `LocalDate`）与 `lastCumTs`、`lastCumVol`、`lastCumAmt`；
   - 仅当 `curTradingDate.isAfter(lastTradingDate)` 时视为新交易日（`deltaV = tick.getVolume()`）；
   - 作业盘中冷启动首笔（`lastCumVol == null`）仅建立基线（`deltaV = 0, deltaA = 0`）；
   - 同日内若 `ts < lastCumTs` 或 `tick.getVolume() < lastCumVol`（乱序到达），置 `deltaV = 0, deltaA = 0` 且不回退 `lastCumVol`，彻底消除乱序把整日累计量灌入单分钟 K 线的问题；
5. 同样将 `MDC.put("trace_id", ...)` 放入 `try/finally`；清理 `KlineAggregate.java` 中已弃用的旧 `AggregateFunction` 误导代码（保留 `Acc` POJO 和常量）。

### Task W3-A-3：对齐 `RuleConditionValidator` 与 Flink 语义 + `once=true` 闭环
1. **`RuleConditionValidator.java`**：
   - `pct()` 保留并校验可选 `window_sec`（`5..3600` 秒整数），不再静默丢弃；
   - 当 `limit == true` 时允许省略 `threshold`（由 Flink 按板块推导）；
   - `pctRangeFields()` 拦截矛盾组合（如 `direction == "up"` 但 `high_pct <= 0`，或 `direction == "down"` 但 `low_pct >= 0`）；
2. **`RuleConditions.java`**：
   - `withinOverlayLifecycle()` 增加周末过滤（`DayOfWeek.SATURDAY`/`SUNDAY` 返回 `false`），并按 `market` 区分时区（`A_SHARE`/`HK`/`US`/`CRYPTO`）；
   - `boardLimitPct()` 识别 `is_st`（如条件 JSON 可选 `st: true` → 5%），并用 `0.01` 价格取整容差避免低价股（如 1.94 → 2.13 涨 9.79%）漏报涨停。
3. **`once=true` 闭环回写 PG**（`services/notify/internal/application/inbox.go`、`pg_store.go`）：
   - `PGStore.RuleByID` 多查 `"condition"::text`（判断是否包含 `"once":true`）；
   - `InboxService.HandleAlertEvent` 在新插入 `alert_record`（`inserted > 0`）且该规则为 `once=true` 时，调用 `store.DisableOnceRule(ctx, evt.RuleId)` 将 `alert_rule.status = 0, version = version + 1` 并写入一条标准 `RULE_DELETE` outbox 事件（契约 K2），实现配额释放与重启不二次触发。

### W3-A 验收命令
```bash
cd flink && mvn -q test
cd ../services/biz-service && mvn -q test -Dtest=RuleConditionValidatorTest
cd ../.. && go test -race ./services/notify/...
```

---

## §W3-B：`w3-ws-scale`（`ws-gateway` 百万连接优化 + 权益复核一致性）

### Owned Files（仅允许修改以下路径）
- `services/ws-gateway/**`
- `services/biz-service/src/main/java/com/hqpush/biz/application/VipCache.java`
- `services/biz-service/src/test/java/com/hqpush/biz/application/VipCacheTest.java`

---

### Task W3-B-1：降低单连接内存与锁争用
1. **单连接内存瘦身**（`services/ws-gateway/internal/transport/ws_server.go`、`domain/conn.go`）：
   - `AlertCh` 容量从 `256` 降至 `32`（单连接节省 ~23KB，20 万连接立省 ~4.6GB）；
   - 在 `websocket.Upgrader` 配置 `WriteBufferPool: &sync.Pool{}`（复用写缓冲，立省 ~800MB）；
   - `QuoteBuffer.Drain()` 改为双 map 交换或 `clear(b.data)` 复用底层 bucket；
   - 增加单用户最大连接数限制 `WS_GATEWAY_MAX_CONNS_PER_USER`（默认 `10`），超限返回 HTTP `429`。
2. **`Hub` 分片锁与 O(1) 计数**（`services/ws-gateway/internal/application/hub.go`）：
   - 将全局单把 `Hub.mu` 拆分为 64 个 shard（按 `fnv32a(userID) % 64` 管用户连接，按 `fnv32a(symKey) % 64` 管 `symIndex`）；
   - `Hub.Count()` 改为读取 `atomic.Int64`（不再持读锁遍历全 map）。
3. **K 线广播预编码**：
   - `SlotConsumer` 在派发 `KlinePush` 前预序列化一次 JSON `[]byte`，各连接直接发送预编码帧，消除数万连接重复 `json.Marshal`。

### Task W3-B-2：消除 Redis 管道风暴、修复权益复核逻辑悖论与升级 `AckForwarder` 并发池
1. **`SubIndex.Touch` 分批限速 + 建连即写 `conn:{uid}`**（`subindex.go`、`ws_server.go`、`main.go`）：
   - 建连成功注册 `Hub` 后立即异步写 `SET conn:{uid} {gatewayID} EX 30`（消除前 0–5s 收不到实时告警的盲窗）；
   - `SubIndex.Touch` 将全量 `UserIDs()` 与 `Symbols()` 按每批 `500` 条拆分 Pipeline 发送，每批间适当让出，杜绝单次 20 万命令打爆 Redis。
2. **修复权益复核器 5 分钟缓存 TTL 逻辑悖论 + `MGET` 批量化**（`reconciler.go`、`repository/user_vip.go`、`VipCache.java`）：
   - **`VipCache.java`**：延长 `user_vip:{uid}` 缓存 TTL 至 `24h`（或保留写入时覆盖），注销/降级不再 `DEL`，而是**显式写入降级墓碑值** `free|0`（TTL 24h），保证 `ws-gateway` 复核器能确定读到 `free` 并立即降级或踢线！
   - **`user_vip.go`**：新增 `PlanTypesBatch(ctx, userIDs []string) (map[string]string, error)` 使用 Redis `MGET` 每批 `500` 个 key 批量查询；去掉冗余双层 `resilience.Call` 嵌套（改用单层超时/熔断）；
   - **`reconciler.go`**：改用 `PlanTypesBatch` 批量复核；每次循环检查 `ctx.Done()`；修复 TOCTOU 竞态（`serveConn` `KlineSubs.Add` 后二次检查 `Ent.Load().KlineAllowed`，且 `reconciler` 对非 VIP 连接始终清理越权周期）。
3. **`AckForwarder` 升级为并发 Worker 池**（`ack_forwarder.go`）：
   - 改为 `16` 个并发 worker goroutine + 共享高并发 `http.Transport`（`MaxIdleConns: 64`, `MaxIdleConnsPerHost: 32`）+ 接入 `resilience.Breaker`，彻底消除单 worker 队头阻塞。

### W3-B 验收命令
```bash
go vet ./services/ws-gateway/...
go test -race ./services/ws-gateway/...
cd services/biz-service && mvn -q test -Dtest=VipCacheTest
```

---

## §W3-C：`w3-tests`（跨语言与高风险链路测试补全 + 最终 Gate 3 验收）

> **执行时机**：仅在 `w3-flink` 和 `w3-ws-scale` 全部合入主干后启动。

### Owned Files（仅允许新增或补充测试文件）
- `packages/secretx/cross_lang_test.go`（新建）
- `services/ws-gateway/internal/application/lease_test.go`（新建）
- `services/ws-gateway/internal/application/ack_forwarder_test.go`（新建）
- `services/ws-gateway/internal/application/subindex_test.go`（新建）
- `services/outbox-publisher/internal/repository/store_test.go`（新建）
- `services/biz-service/src/test/java/com/hqpush/biz/application/CrossLangSecretBoxTest.java`（新建）
- `flink/src/test/java/com/hqpush/flink/function/RuleMatchFunctionTest.java`（新建）
- `flink/src/test/java/com/hqpush/flink/function/KlineWindowFunctionTest.java`（新建）

### Task W3-C-1：补齐关键盲区单测
1. **Java ↔ Go 跨语言密文互解密回归**：使用固定测试向量（32B 测试 key + 67B `sk_...` 明文 + Java 无填充密文），确保 Go `secretx.Decrypt` 与 Java `SecretBox.decrypt` 双向 100% 互通。
2. **Flink 核心算子测试**（使用 Flink `KeyedTwoInputStreamOperatorTestHarness` / `KeyedOneInputStreamOperatorTestHarness`）：
   - `RuleMatchFunctionTest`：验证 `UPSERT`/`DELETE` 版本乱序防复活、`window_sec` 脉冲受冷却和交易时段约束、`once=true` 不重复触发、`expire_at` 到期不触发、`detailJson` 含 `changeRate`；
   - `KlineWindowFunctionTest`：验证乱序 Tick 在 5s Watermark 内不提前截断 bar、同日乱序 `volume` 回落不触发整日累计量暴增、跨交易日正确按新日量累加、乱序不覆盖更晚 `close`。
3. **Go 核心高风险路径测试**：
   - `ack_forwarder_test.go`：验证并发转发携带 `user_id`、4xx 不重试、5xx 重试、队列满计数；
   - `subindex_test.go`：验证引用计数归零才取消订阅、分批 Touch；
   - `lease_test.go`：验证 Lua 脚本 `fencing_token` 不匹配时拒绝续租和释放。

### W3-C 最终全仓四门禁验收命令（Gate 3）
```bash
make check
(cd ai-query && pytest -q)
(cd services/biz-service && mvn -q test)
(cd flink && mvn -q test)
npm run check && npm run typecheck && npm test
```

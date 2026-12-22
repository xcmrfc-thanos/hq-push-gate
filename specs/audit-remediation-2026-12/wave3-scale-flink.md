# Wave 3 任务书：Flink 拆片规模化重构、WS 百万连接优化与全链路测试补全

> **前置条件**：Wave 2 已合入主分支且 Gate 2 全绿。
> **针对 `DeepSeek-V4.1-Flash-1214` 的结构优化**：
> - 原 `w3-flink` 拆为两个独立、零冲突的小切片：**`w3-flink-rules`（§W3-A1）** 与 **`w3-flink-kline`（§W3-A2）**，降低单 Worker 有状态流计算的复杂度与上下文长度，可直接与 **`w3-ws-scale`（§W3-B）** 3 路并行；
> - 每个 Flink 切片显式列出**状态机不变量（Invariants）与必测负例矩阵**；若任一 Flink 切片在 Flash 上经过 2 轮测试未过，Coordinator 直接热切强推理模型收尾。
> - **`w3-tests`（§W3-C）** 仅在以上三者合入后再执行。

---

## §W3-A1：`w3-flink-rules`（百万规则 `KeyedCoProcessFunction` 重构 + 语义对齐 + `once` 闭环）

### Owned Files（仅允许修改以下路径）
- `flink/src/main/java/com/hqpush/flink/job/TickRuleJob.java`
- `flink/src/main/java/com/hqpush/flink/job/DebugMatchJob.java`
- `flink/src/main/java/com/hqpush/flink/function/RuleMatchFunction.java`
- `flink/src/main/java/com/hqpush/flink/function/RuleConditions.java`
- 新建：`flink/src/main/java/com/hqpush/flink/serde/ProtoTypeSerializer.java`（及配套 `ProtoTypeSerializerSnapshot`）
- `flink/src/test/java/com/hqpush/flink/function/RuleConditionsTest.java`
- 新建：`flink/src/test/java/com/hqpush/flink/function/RuleMatchFunctionTest.java`
- `services/biz-service/src/main/java/com/hqpush/biz/application/RuleConditionValidator.java`
- `services/biz-service/src/test/java/com/hqpush/biz/application/RuleConditionValidatorTest.java`
- `services/notify/internal/application/inbox.go`、`services/notify/internal/application/inbox_test.go`
- `services/notify/internal/repository/pg_store.go`

---

### Task W3-A1-1：将 `RuleMatchFunction` 重构为 `keyBy(market:symbol)` + `KeyedCoProcessFunction`
**必须满足的 6 条状态机不变量（Invariants）**：
1. **单 Key 局部性**：禁止使用 `BroadcastState` 与 `ctx.applyToKeyedState`；所有规则与运行态均归属当前 `market:symbol` Key，任意规则变更均为 O(1) 状态读写。
2. **版本单调与防复活**：维护 `MapState<String, Long> deletedVerState`（TTL 7 天）；对 `UPSERT` 与 `DELETE` **均校验** `rule.getVersion() >= max(existingRuleVer, deletedVer)`，旧版本乱序到达直接丢弃，已删规则永不被迟到 `UPSERT` 复活。
3. **生命周期与冷却前置**：`expire_at` / `session`（`withinOverlayLifecycle`）与 `cooldownSec` 检查**必须在 `window_sec` 脉冲分支之前执行**，脉冲规则不可绕过冷却、交易时段或 `once`。
4. **过期自动清理**：收到带 `expire_at > 0` 的规则时注册对应处理/事件时间清理或定时淘汰；同时为 `lastTrigger`、`onceFired`、`spikeRefPrice`、`spikeRefTs` 配置 `StateTtlConfig`（30 天 TTL + `cleanupInRocksdbCompactFilter(1000)`）。
5. **非 Kryo 序列化 + 可靠 Checkpoint + 同步 `DebugMatchJob`**：`TickRuleJob` 为 `Tick`/`RuleMsg`/`AlertEvent` 注册轻量 `ProtoTypeSerializer`（基于 `Message.toByteArray()` / `Parser.parseFrom()`）；**严格遵守 B21 修复口径**——`fromSource` 传 `WatermarkStrategy.noWatermarks()`，再流级挂载 `.assignTimestampsAndWatermarks(WatermarkStrategy.<Tick>forBoundedOutOfOrderness(Duration.ofSeconds(5)).withIdleness(Duration.ofSeconds(15)).withTimestampAssigner(...))` 且 `env.getConfig().setAutoWatermarkInterval(1000)`；`ticks` 与 `rules` 统一 `keyBy(x -> x.getMarket().name() + ":" + x.getSymbol())`；Checkpoint 配置 `timeout=120s`、`minPause=15s`、`tolerableFailures=3`、`RETAIN_ON_CANCEL`；**同步改造 `DebugMatchJob.java:50-51`** 从 `rules.broadcast(RULES_DESCRIPTOR)` 改为 `rules.keyBy(...)` 防止编译报错！
6. **日志与输出洁净**：`detail()` 必须使用 `String.format(Locale.ROOT, ...)` 并输出 `"changeRate"`（百分比浮点）；`MDC.put("trace_id", ...)` 必须在 `try { ... } finally { MDC.remove("trace_id"); }` 中。

### Task W3-A1-2：对齐 `RuleConditionValidator` 与 `RuleConditions` + `once=true` 闭环
1. **`RuleConditionValidator.java`**：
   - `pct()` 保留并校验可选 `window_sec`（整数 `5..3600`），不再静默丢弃；
   - `limit == true` 时允许省略 `threshold`（由 Flink 按板块推导）；
   - `pctRangeFields()` 拦截矛盾组合（`direction == "up"` 且 `high_pct <= 0`，或 `direction == "down"` 且 `low_pct >= 0`）。
2. **`RuleConditions.java`**：
   - `withinOverlayLifecycle()` 增加周末拒绝（`SATURDAY`/`SUNDAY` 返回 `false`），并按 `market` 选时区（`A_SHARE`: Asia/Shanghai、`HK`: Asia/Hong_Kong、`US`: America/New_York、`CRYPTO`: 恒开市）；
   - `boardLimitPct()` 识别 `st: true`（5%）并加 `0.01` 元取整容差避免低价股（如 1.94→2.13）漏报涨停。
3. **`once=true` 闭环回写 PG**（`services/notify/internal/application/inbox.go`、`pg_store.go`）：
   - `PGStore.RuleByID` 多查 `COALESCE("condition"::text, '')` 判定是否 `once=true`；
   - `InboxService.HandleAlertEvent` 在新插入 `alert_record`（`inserted > 0`）且该规则为 `once=true` 时，调用 `store.DisableOnceRule(ctx, evt.RuleId)`（事务内 `UPDATE alert_rule SET status = 0, version = version + 1 WHERE id = $1 AND status = 1 RETURNING ...` + 写入标准 `RULE_DELETE` outbox，遵守契约 K2）。

### 必写测试（`RuleMatchFunctionTest.java` — 复用现有 `flink-clients` 本地 MiniCluster，零新增 Maven 依赖）
> **重要约束**：`flink/pom.xml` 不含 `flink-test-utils`/`test-jar` 且**不得修改 `flink/pom.xml`**。请仿照 `KlineJobLocalTest.java`，使用 `StreamExecutionEnvironment.getExecutionEnvironment()`（`setParallelism(1)`）+ `fromCollection` / `WatermarkStrategy` + `executeAndCollect` 本地运行测试（也可补充纯单元直测辅助方法）。
必须覆盖 6 个负例/边界：
1. `UPSERT v1 → DELETE v2 → 迟到 UPSERT v1`：不复活、不触发告警；
2. `UPSERT v2 → 迟到 DELETE v1`：旧删除不删新规则；
3. `window_sec` 脉冲规则在冷却期内二次触发被拦截；
4. `once=true` 规则连续 2 笔命中 Tick 仅触发 1 次；
5. `expire_at` 已过期规则不触发；
6. 触发产出的 `detailJson` 含合法 JSON 与 `"changeRate"` 字段。

### W3-A1 验收命令
```bash
cd flink && mvn -q test -Dtest="Rule*Test"
cd ../services/biz-service && mvn -q test -Dtest=RuleConditionValidatorTest
cd ../.. && go test -race ./services/notify/...
```

---

## §W3-A2：`w3-flink-kline`（`KlineWindowFunction` 乱序修复与 Watermark 闭窗）

### Owned Files（仅允许修改以下路径）
- `flink/src/main/java/com/hqpush/flink/job/KlineJob.java`
- `flink/src/main/java/com/hqpush/flink/function/KlineWindowFunction.java`
- `flink/src/main/java/com/hqpush/flink/function/KlineAggregate.java`
- `flink/src/test/java/com/hqpush/flink/job/KlineJobLocalTest.java`
- 新建：`flink/src/test/java/com/hqpush/flink/function/KlineWindowFunctionTest.java`

---

### Task W3-A2-1：重写 `KlineWindowFunction` 窗口与累计量差值状态机
**必须满足的 5 条状态机不变量（Invariants）**：
1. **严格按 Watermark 闭窗**：用 `MapState<Long, Acc> windowsState` 按 `windowStart = (ts / WINDOW_MS) * WINDOW_MS` 缓冲活跃桶；每新建桶注册 `ctx.timerService().registerEventTimeTimer(windowStart + WINDOW_MS - 1)`，**仅在 `onTimer` 中发射并移除桶**，绝不在收到下一分钟首笔 Tick 时强行提前截断上一分钟！
2. **迟到数据安全丢弃**：若 `windowStart < watermark_window`（`ctx.timerService().currentWatermark() > windowStart + WINDOW_MS - 1`）直接丢弃并计日志/指标，不重建已闭合窗口。
3. **乱序不破坏 OHLC**：`Acc` 记录 `openTs` / `closeTs`；仅当 `ts < acc.openTs` 更新 `open`，`ts >= acc.closeTs` 更新 `close`；`high = max`、`low = min`。
4. **累计量差值防暴增**：
   - 维护 `ValueState<LocalDate> lastTradingDate`（按市场时区转换，如 A 股 `Asia/Shanghai`）、`ValueState<Long> lastCumTs`、`ValueState<Double> lastCumVol`、`ValueState<Double> lastCumAmt`；
   - **情况 A（冷启动首笔，`lastCumVol == null`）**：记录基线（`lastCumVol = tick.vol`, `lastCumTs = ts`, `lastTradingDate = curDate`）。提供可选构造开关 `baselineOnFirstTick`（默认 `false` 时 `deltaV = tick.vol, deltaA = tick.amt`，保持与既有 `KlineJobLocalTest` 开盘首笔断言 100% 兼容；生产 `KlineJob` 或设为 `true` 时冷启动首笔 `deltaV = 0, deltaA = 0`，避免盘中重启灌入全上午累计量）；
   - **情况 B（新交易日，`curDate.isAfter(lastTradingDate)`）**：重置基线，`deltaV = tick.vol, deltaA = tick.amt`；
   - **情况 C（同日正常递增，`ts >= lastCumTs && tick.vol >= lastCumVol`）**：`deltaV = tick.vol - lastCumVol`，`deltaA = max(0, tick.amt - lastCumAmt)`，更新基线；
   - **情况 D（同日乱序回落，`ts < lastCumTs || tick.vol < lastCumVol`）**：`deltaV = 0, deltaA = 0`，**不回退 `lastCumVol`/`lastCumTs`**！
5. **洁净上下文与清理死代码**：`MDC.put("trace_id", ...)` 放入 `try/finally`；清理 `KlineAggregate.java` 中已弃用的旧 `AggregateFunction` 误导实现（保留 `Acc` 与常量）；`KlineJob` 补齐 Checkpoint 配置（`timeout=120s`, `minPause=15s`, `RETAIN_ON_CANCEL`）。

### 必写测试（`KlineWindowFunctionTest.java` — 复用本地 MiniCluster，零新增 Maven 依赖）
> **重要约束**：`flink/pom.xml` 不含 `flink-test-utils`，禁止改 `pom.xml`；直接仿照 `KlineJobLocalTest.java` 用 `StreamExecutionEnvironment`（`setParallelism(1)`）+ `forBoundedOutOfOrderness(Duration.ofSeconds(5))` 运行并断言。同时确保既有 `KlineJobLocalTest` 全部通过。
必须覆盖 5 个边界用例：
1. **5s 乱序不截断**：T+1 分钟第 1 秒的 Tick 先到达，随后 T 分钟第 58 秒的 Tick 到达（Watermark 尚未越过 T 分钟），断言 T 分钟 K 线包含第 58 秒价格作为 `close`；
2. **同日乱序不暴增量**：累计量 `1000 → 1200 → 1150(旧ts乱序)`，断言单分钟总量为 `1200`（`baselineOnFirstTick=false`）或 `200`（`baselineOnFirstTick=true`），绝非 `2350`/`1350`；
3. **盘中冷启动基线模式**：`baselineOnFirstTick=true` 时，首笔 `vol=500000` 后第二笔 `vol=500300`，断言单分钟总量为 `300`；
4. **跨交易日重置累计量**：次日首笔 `vol=800`（远小于昨日 `500300`），断言次日首根 K 线 `volume=800`；
5. **窗内乱序不覆写 `close`**：`ts=10:00:50(price=11)` 先到，`ts=10:00:10(price=10)` 后到，断言 `open=10, close=11`。

### W3-A2 验收命令
```bash
cd flink && mvn -q test -Dtest="Kline*Test"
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
   - `AlertCh` 容量从 `256` 降至 `32`（单连接省 ~23KB，20 万连接立省 ~4.6GB）；
   - `websocket.Upgrader` 配置 `WriteBufferPool: &sync.Pool{}`；
   - `QuoteBuffer.Drain()` 改用双 map 交换或 `clear(b.data)`；
   - 增加单用户最大连接数限制 `WS_GATEWAY_MAX_CONNS_PER_USER`（默认 `10`），超限返回 HTTP `429`。
2. **`Hub` 64 分片锁与 O(1) 计数**（`services/ws-gateway/internal/application/hub.go`）：
   - 将全局单把 `Hub.mu` 拆分为 64 个 shard（按 `fnv32a(userID) % 64` 管用户连接，按 `fnv32a(symKey) % 64` 管 `symIndex`）；
   - `Hub.Count()` 改为读取 `atomic.Int64`（不再持读锁遍历全 map）。
3. **K 线广播预编码**：
   - `SlotConsumer` 在派发 `KlinePush` 前预序列化一次 JSON `[]byte`，各连接直接发送预编码帧。

### Task W3-B-2：消除 Redis 管道风暴、修复权益复核逻辑悖论与升级 `AckForwarder` 并发池
1. **`SubIndex.Touch` 分批限速 + 建连即写 `conn:{uid}`**（`subindex.go`、`ws_server.go`、`main.go`）：
   - 建连成功注册 `Hub` 后立即异步写 `SET conn:{uid} {gatewayID} EX 30`（消除前 0–5s 收不到实时告警盲窗）；
   - `SubIndex.Touch` 将 `UserIDs()` 与 `Symbols()` 按每批 `500` 条拆分 Pipeline 发送，杜绝单次 20 万命令打爆 Redis。
2. **修复权益复核器 5 分钟缓存 TTL 逻辑悖论 + `MGET` 批量化**（`reconciler.go`、`repository/user_vip.go`、`VipCache.java`）：
   - **`VipCache.java`**：将 `user_vip:{uid}` 缓存 TTL 延至 `24h`（不再 5 分钟过期）；`evict(userId)` 保持显式删除兼容单测或改写墓碑 `free|0`（TTL 24h）并同步更新 `VipCacheTest.java`（推荐：`evict(userId)` 直接改为写入降级墓碑 `free|0`（TTL 24h），保证所有现有调用 `vipCache.evict(uid)` 的注销/降级/清理路径零改动自动生效，同时同步更新 `VipCacheTest` 断言！）。
   - **`user_vip.go`**：新增 `PlanTypesBatch(ctx, userIDs []string) (map[string]string, error)` 使用 Redis `MGET` 每批 `500` 个 key 批量查询；去掉冗余双层 `resilience.Call` 嵌套；
   - **`reconciler.go`**：改用 `PlanTypesBatch` 批量复核；每次循环检查 `ctx.Done()`；修复 TOCTOU 竞态（`serveConn` `KlineSubs.Add` 后二次检查 `Ent.Load().KlineAllowed`，且 `reconciler` 对非 VIP 连接始终自愈清理越权周期）。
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

> **执行时机**：仅在 `w3-flink-rules`、`w3-flink-kline`、`w3-ws-scale` 全部合入主干后启动。

### Owned Files（仅允许新增或补充测试文件）
- `packages/secretx/cross_lang_test.go`（新建）
- `services/ws-gateway/internal/application/lease_test.go`（新建）
- `services/ws-gateway/internal/application/ack_forwarder_test.go`（新建）
- `services/ws-gateway/internal/application/subindex_test.go`（新建）
- `services/outbox-publisher/internal/repository/store_test.go`（新建）
- `services/biz-service/src/test/java/com/hqpush/biz/application/CrossLangSecretBoxTest.java`（新建）

### Task W3-C-1：补齐跨模块与高风险盲区单测
1. **Java ↔ Go 跨语言密文互解密回归**：使用固定 32B 测试 key + 67B `sk_...` 明文 + Java 无填充密文向量，验证 Go `secretx.Decrypt` 与 Java `SecretBox.decrypt` 双向 100% 互通。
2. **Go 高风险路径测试**：
   - `ack_forwarder_test.go`：并发转发携带 `user_id`、4xx 不重试、5xx 重试、队列满计数；
   - `subindex_test.go`：引用计数归零才取消订阅、每批 500 分批 Touch；
   - `lease_test.go`：Lua 脚本 `fencing_token` 不匹配时拒绝续租和释放；
   - `outbox-publisher/store_test.go`：超时 `PROCESSING` 回收递增 `retry_count`、状态/版本不匹配时 `MarkFailed` 不覆盖已 `PUBLISHED` 行。

### W3-C 最终全仓四门禁验收命令（Gate 3）
```bash
make check
(cd ai-query && pytest -q)
(cd services/biz-service && mvn -q test)
(cd flink && mvn -q test)
npm run check && npm run typecheck && npm test
```

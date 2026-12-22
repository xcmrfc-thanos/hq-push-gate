# Wave 1 任务书：核心 P0 阻断缺陷与安全漏洞止血

> **前置条件**：Wave 0 已合入主分支且 Gate 0 全绿。
> **并行度**：本波次包含 3 个完全无文件冲突的并行 Worker：`w1-ai-query`（§W1-A）、`w1-ws-quote`（§W1-B）、`w1-biz-notify`（§W1-C）。

---

## §W1-A：`w1-ai-query`（AI 查询全量 P0/P1 修复）

### Owned Files（仅允许修改以下路径）
- `ai-query/**`

---

### Task W1-A-1：修复 `ClickHouseReader` 环境变量失效 + 切换读宽表 `stock_snapshot_latest` + 改为 HTTP `POST`
**位置**：`ai-query/app/infrastructure/clickhouse.py`、`ai-query/app/main.py`
1. **修复默认参数覆盖环境变量 Bug**（`clickhouse.py:136-140`）：
   - 签名改为 `user: str | None = None, password: str | None = None`；
   - 实现改为：
     ```python
     self.user = user if user is not None else os.environ.get("HQ_CLICKHOUSE_USER", "hqpush")
     self.password = password if password is not None else os.environ.get("HQ_CLICKHOUSE_PASSWORD", "hqpush")
     ```
   - `HQ_PROFILE=prod` 时，在 `main.py` lifespan 校验 `HQ_CLICKHOUSE_PASSWORD` 不能是默认 `"hqpush"` 或空（仅在设置 `HQ_CLICKHOUSE_URL` 时检查，不破坏离线单测）。
2. **快照查询切读宽表 `stock_snapshot_latest`**（`clickhouse.py:150-241`）：
   - 新增配置开关 `HQ_AI_SCREEN_SNAPSHOT_TABLE`（默认 `"stock_snapshot_latest"`，白名单仅允许 `{"stock_snapshot_latest", "tick_local"}`，允许回滚到 `tick_local`）；
   - 默认查 `stock_snapshot_latest`：
     ```sql
     SELECT symbol,
            argMax(last_price, (ts_ms, ingest_version)) AS last_price,
            argMax(pre_close, (ts_ms, ingest_version))  AS pre_close,
            if(argMax(pre_close, (ts_ms, ingest_version)) > 0,
               (argMax(last_price, (ts_ms, ingest_version)) - argMax(pre_close, (ts_ms, ingest_version)))
               / argMax(pre_close, (ts_ms, ingest_version)) * 100.0,
               0.0) AS pct,
            argMax(volume, (ts_ms, ingest_version))     AS volume,
            argMax(amount, (ts_ms, ingest_version))     AS amount
     FROM stock_snapshot_latest
     WHERE ...
     GROUP BY symbol
     ```
   - `DEFAULT_LOOKBACK_DAYS` 对齐文档改为 `7`（仍支持 `HQ_AI_SCREEN_LOOKBACK_DAYS` 覆盖）；
   - `stock_daily_indicator` 子查询增加近 30 天分区裁剪 `AND date >= today() - 30`（参数化）且按 `(date, ingest_version)` 取 `argMax`，避免全历史扫描与未 merge 抖动。
3. **改用 HTTP `POST` 提交 SQL 与参数，杜绝 6000 标的 414 URI Too Long**（`clickhouse.py:242-274`）：
   - 将 `self._http.get(self.base + "/?" + qs)` 改为：
     - 将 SQL 放在 `POST` body（`content=sql.encode("utf-8")`）；
     - 或者使用 `multipart/form-data` / `application/x-www-form-urlencoded` 传 `query` 和 `param_*`（注意 ClickHouse HTTP 接口支持 `POST /?param_mkt=...` + SQL in body，但 `param_syms` 仍可能长达 60KB，因此使用 **`POST /` + `data={"query": sql, **{f"param_{k}": v for k, v in params.items()}}`** 即 `application/x-www-form-urlencoded` 表单体，全部参数在 body 中传输，彻底无 URL 长度限制！）；
   - 在 `ClickHouseReader` 中增加 `close()` 方法并在 `main.py` lifespan `finally` 中调用。

### Task W1-A-2：修复 `CondCache` 缓存僵尸实时行情 & 复用连接池
**位置**：`ai-query/app/application/nl2cond.py`、`ai-query/app/infrastructure/redis_cache.py`、`ai-query/app/main.py`
1. **禁止将实时行情 `symbols` 缓存 30 分钟**（`nl2cond.py:213-246`）：
   - `CondCache` 改为**仅缓存 `NL -> 解析后的条件对象 / UnknownResult`**（缓存 key 保持 `cache_key(q)`，不含行情快照）；
   - `query()` 与 `parse_only()` 共享此解析缓存：命中缓存跳过 LLM 调用（`cached=True`），但若为有效条件，**仍实时执行 `_screen_rows(cond, market=market, limit=limit, sort_by=sort_by)`**，保证行情价格实时且 `limit`/`sort_by`/`market` 永远生效；
   - `UnknownResult` 命中缓存直接返回（无行情可查）。
2. **复用 `lifespan` 中的 `rdb`**：
   - `CondCache.__init__(self, url: str | None = None, rdb=None)`：传入 `rdb` 时直接复用；独立构造时保留兼容，并在 `main.py` `finally` 中仅对自有连接调用 `aclose()`。

### Task W1-A-3：修复 `Quota` 全站配额 DoS + `FewshotRepo` Prompt 投毒 + `ai_chat` 输入校验 + `_extract_json`
1. **修复 `Quota.check_and_incr()` 单人打光全站配额**（`ai-query/app/infrastructure/llm_gateway.py:120-143`）：
   - 调整检查顺序：**先检 `per_user` → 再检 `per_ip` → 最后检 `global`**；
   - 更佳实现（必做）：Redis 侧用单段 Lua 脚本（或先只读 `MGET` 校验三个维度均 `< limit`，再 `INCR`+`EXPIRE`），确保任意维度超限时**不扣减**其他维度配额！Redis 降级内存模式同理先检查全维度未超限再统一 `+1`。
2. **修复 Few-shot 线上自动 `ACTIVE` 投毒风险**（`ai-query/app/infrastructure/fewshot_repo.py:81-84`）：
   - `record_resolved()` 新增入库状态改为 `"PENDING"`（而非 `"ACTIVE"`），需管理员通过 `/internal/v1/fewshot/{id}` 审核置为 `ACTIVE` 后才进入 prompt 检索；已有 `ACTIVE` 样本匹配时仍允许 `hit_count + 1`。
3. **加固 `ai_chat` 上下文校验与大小限制**（`ai-query/app/application/nl2cond.py:143-170`、`ai-query/app/api/routes.py:210-217`）：
   - 在把 `prev_condition` / `prev_filters` 拼进 LLM Prompt 前，强制分别过 `parse_condition(prev_condition)`（若是 `UnknownResult` 则忽略置 `None`）与 `parse_filters(prev_filters)`，仅序列化规范化后的安全对象，彻底杜绝通过 `prev_*` 注入任意文本或超大 JSON；
   - 放宽 `ai_chat` 的 `max_tokens` 从 `500` 到 `800`，避免复杂组合条件被截断。
4. **修复 `_extract_json` 遇到字符串内大括号误截断**（`ai-query/app/domain/condition.py:329-341`）：
   - 改用 `json.JSONDecoder().raw_decode(text, start)` 循环尝试每个 `{` 位置，精准提取第一个合法 JSON 对象。
5. **修复 `symbol_meta.filter_symbols` 静默降级返回未过滤数据**（`ai-query/app/infrastructure/symbol_repo.py:150-152`、`nl2cond.py:249-280`）：
   - 当用户显式传入非空 `filters` 时，若 PG 不可用或查询失败，**不得静默返回全市场未过滤结果**：在 `filter_symbols` 抛出明确异常 `FilterBackendUnavailableError`（或在响应中返回明确的 `503` 错误 `{code: 50311, msg: "symbol filter store unavailable"}`），同时 `lookup()`（纯名称补全）仍保持 best-effort 降级。
6. **优化 `trace_middleware` 避免每请求重解析 `TrustedProxyConfig`**（`ai-query/app/main.py:92-99`）：
   - 按 `os.environ.get("HQ_TRUSTED_PROXIES")` 缓存 `TrustedProxyConfig`（支持单测 monkeypatch 环境变量即时生效）。
7. **生产启用 JWT 验签门禁**（`ai-query/app/main.py:150-162`）：
   - 在 `HQ_PROFILE=prod` 下若未配置 `HQ_JWT_SECRET`，记录明确安全告警或按 `AI_REQUIRE_JWT_SIG=1` fail-fast。

### W1-A 必写测试与验收命令
在 `ai-query/app/tests/` 新增/更新单测覆盖：
- `ClickHouseReader()` 读环境变量 `HQ_CLICKHOUSE_USER`/`HQ_CLICKHOUSE_PASSWORD`、生成 `stock_snapshot_latest` SQL、使用 HTTP `POST` 表单提交、`stock_daily_indicator` 带 `date >=` 裁剪；
- `AIQueryService.query()` 二次调用命中条件缓存但执行实时 `ck.screen()` 且响应不同 `limit`；
- `Quota` 某单用户超限 100 次后，另一正常用户仍可调用（`daily_global` 未被污染耗尽）；
- `FewshotRepo.record_resolved` 新样本状态为 `PENDING`；
- `_extract_json` 正确解析含 `{foo}` 的 `explain` 文本；
- `ai_chat` 拒绝非法 `prev_condition` / `prev_filters`；
- `filter_symbols` DB 异常时不返回未过滤标的。

```bash
cd ai-query && pytest -q
```

---

## §W1-B：`w1-ws-quote`（`ws-gateway` 与 `quote-push` 全部 P0/High 缺陷修复）

### Owned Files（仅允许修改以下路径）
- `services/ws-gateway/**`
- `services/quote-push/**`
- `packages/contract/wsproto/**`

---

### Task W1-B-1：修复 `quote-push` Panic、吞吐瓶颈与退出冲刷
1. **修复 K 线推送必现 Panic**（`services/quote-push/cmd/quote-push/main.go:192`）：
   - 将 `klinePublished.WithLabelValues().Inc()` 改为 `klinePublished.WithLabelValues(key).Inc()`。
2. **修复 64 槽位串行发布击穿 200ms 窗口**（`services/quote-push/cmd/quote-push/main.go:356-380`）：
   - 在 `flush()` 中收集全部待发消息 `[]kafkax.BatchItem`（带槽位 key 与 `WsPushMsg`），改用 `writer.PublishProtoBatch(ctx, contract.TopicWsPush, items)` 一次性批量发送（保留熔断与退避重试逻辑）。
3. **修复 `Router.Resolve` 串行 `SMEMBERS` 与单点失败丢全批**（`services/quote-push/internal/application/router.go:42-65, 101-160`、`internal/repository/redis_store.go`）：
   - 在 `RedisStore` 新增 `GatewaysOfSymbols(ctx, symKeys []string) (map[string][]string, error)` 使用单次 Redis Pipeline 批量 `SMEMBERS`；
   - `Router.Resolve` 仅对缓存 miss 的 symbol 批量查询，单 symbol 错误降级跳过而不中断整批；
   - `routeCache` 增加 TTL ±20% 随机抖动防止集体过期、增加最大条目上限或定期清理过期条目，且 `gatewaySlots` 缓存直接存 `[]uint32` 不做 `string <-> uint32` 反复转换。
4. **修复 `snapshot_kline` 消费细节与退出顺序**（`services/quote-push/cmd/quote-push/main.go:146-198, 219-232`）：
   - `snapshot_kline` 消费者设 `StartFromLatest: true`；提取 `kafkax.ContextWithTrace(ctx, m)`；记录 `WriteKlineCur` 错误日志与指标；
   - 消费循环 `FetchMessage` 报错增加指数退避（100ms → 2s）防止刷屏死循环；
   - 退出顺序改为：先停消费循环 → 执行最后一次 `flush()` 冲刷残留窗口 → 再提交 `pending` offset。

### Task W1-B-2：修复 `ws-gateway` 4 个 Critical 缺陷
1. **修复 `serveConn` defer LIFO 死锁与双向关闭**（`services/ws-gateway/internal/transport/ws_server.go:235-244, 349-397`）：
   - 调整清理顺序：确保 `serveConn` 退出时**先 `c.CloseOnceClose()` + `_ = conn.Close()` → 再等待 `<-writeDone` → 最后 `s.hub.Unregister(c)`**；
   - 在 `writeLoop` 的 `defer` 中同样调用 `c.CloseOnceClose()` 与 `_ = conn.Close()`，保证写超时/断连立即唤醒并终止读循环。
2. **修复 `writeLoop` 任意事件重置行情 Timer 饿死行情**（`services/ws-gateway/internal/transport/ws_server.go:364-396`）：
   - 将 `timer.Reset(c.Ent.Load().QuoteInterval)` 移入 `case <-timer.C:` 分支内部，严禁在其他事件分支重置行情定时器！
3. **修复 `SubIndex.Unsubscribe` 单连接退订切断整台网关路由 & 断连清理**（`services/ws-gateway/internal/application/hub.go`、`ws_server.go:296-300`、`subindex.go:38-64`）：
   - 修改 `Hub.LinkSym` 返回本实例首次从 0→1 的 `added []string`；
   - 修改 `Hub.UnlinkSym` 与 `Hub.Unregister` 返回本实例引用计数归零的 `removed []string`；
   - `ws_server.go` 仅对 `removed` 调用 `s.subs.Unsubscribe(ctx, removed...)`（退订与断连均调用）；
   - `SubIndex.Touch` 对活跃 symbol 使用 `SADD` + `EXPIRE`（确保自愈），并对 `symKey` 在 `ws_server.go` 增加正则白名单校验 `^[A-Z0-9_]+:[A-Za-z0-9._-]{1,32}$`。
4. **修复 `slot_consumer` 与 `lease` 分布式一致性**（`services/ws-gateway/internal/application/slot_consumer.go`、`lease.go`、`internal/repository/offset_store.go`）：
   - `lease.go`：`leaseScript` 与 `releaseLeaseScript` 续租和释放均同时校验 `gateway_id` 与 `fencing_token`；每次新获租约递增 `version` 与 `fencing_token`；`tick()` 缩小 `m.mu` 锁范围，避免持锁期间阻塞 `/readyz`；
   - `offset_store.go`：将 offset TTL 从 `2*time.Hour` 调整为 `50*time.Minute`（略小于 `ws_push` 1h 保留期），新增带 fencing Lua 校验的 `SetSlotOffsetFenced(ctx, slot, gwID, fencing, offset)`（仅当 `gwslease:{slot}` 匹配时才写入）；
   - `slot_consumer.go`：
     - `!leaseStillValid(ctx)` 时**不推进 `pending`、不提交 offset**；
     - `lastCommitted` 仅在 `SetSlotOffsetFenced` 返回 `nil` 后更新；
     - `GetSlotOffset` 遇 Redis 错误退避重试（不直接静默跳 `LastOffset`）；
     - `FetchMessage` 遇错误增加退避（100ms → 2s），捕获 `OffsetOutOfRange` 时重置到 `LastOffset` 并打告警日志。

### Task W1-B-3：修复 `ws-gateway` 协议、安全与优雅摘流缺陷
1. **回复应用层 `pong` 帧**（`ws_server.go:275-276`）：在 `Conn` 增加 `PongCh chan struct{}`（cap=1），收到 `TypePing` 时非阻塞写入 `PongCh`，由 `writeLoop` 下发 `{"type":"pong"}`。
2. **修复子协议传 Token 握手必败**（`ws_server.go:197-208`）：当通过 `Sec-WebSocket-Protocol` 传 token 时，构造 `respHeader := http.Header{"Sec-WebSocket-Protocol": []string{chosenProto}}` 传给 `s.upgrader.Upgrade(w, r, respHeader)`。
3. **补齐 `JWTAuth` 校验与 `Origin` 白名单**（`ws_server.go:63-88, 129`、`config.go`）：
   - `jwt.Parse` 增加 `jwt.WithValidMethods([]string{"HS256"})` 与 `jwt.WithExpirationRequired()`；
   - 支持 `WS_GATEWAY_ALLOWED_ORIGINS`（逗号分隔，空时保留默认同源检查）；
   - `TicketAuth` 在消耗一次性 `GETDEL` 票据前先检 `websocket.IsWebSocketUpgrade(r)` 并透传 `r.Context()`。
4. **修复优雅摘流（Drain）时序错乱**（`services/ws-gateway/cmd/ws-gateway/main.go:138-157`）：
   - 拆分 `signalCtx` 与 `workCtx`：收到 SIGTERM 后先 `draining.Store(true)` + 广播 `drain` 帧 + 等待 `DrainGrace`（期间保持 `AckForwarder` 存活处理在途 ACK），然后再取消 `workCtx` 停 `SlotConsumer` → `releaseAll` → 排空 `AckForwarder` → `srv.Shutdown()`。
5. **对齐 `AckForwarder` 契约 K3**（`services/ws-gateway/internal/application/ack_forwarder.go`）：
   - `Forward` 携带 `userID` 并在 POST `/internal/alerts/ack` JSON 中发送 `{"delivery_id": ..., "user_id": ...}`；
   - 每次响应前 `_, _ = io.Copy(io.Discard, resp.Body)` 恢复 TCP Keep-Alive 复用；4xx 不重试；队列满计入 `acksFailed` 指标。
6. **优化 `wsproto.Encode` 与浮点精度对齐**（`packages/contract/wsproto/wsproto.go`、`slot_consumer.go:216-221`）：
   - `wsproto.Encode` 改为单次结构体 `json.Marshal`；`slot_consumer` 涨跌幅四舍五入到 2 位小数与 `quote-push` 一致；
   - 修正 `ws-gateway/cmd/ws-gateway/main.go:80-83` 指标用 `.Add(float64(n))`。

### W1-B 必写测试与验收命令
- `services/quote-push/cmd/quote-push/main_test.go`：覆盖 K 线消费写入指标不 panic、`flush` 批量发布；
- `services/ws-gateway/internal/transport/ws_server_test.go`：覆盖限速踢人后 goroutine 正常退出不死锁、高频告警/K线事件下行情帧不被饿死、单连接 `unsub` 不误删同实例其他连接路由、`ping` 收到 `pong`、子协议握手回显 `Sec-WebSocket-Protocol`；
- `services/ws-gateway/internal/application/slot_consumer_test.go`：覆盖失租不提交 offset。

```bash
go vet ./services/ws-gateway/... ./services/quote-push/... ./packages/contract/wsproto/...
go test -race ./services/ws-gateway/... ./services/quote-push/... ./packages/contract/wsproto/...
```

---

## §W1-C：`w1-biz-notify`（`biz-service` 与 `notify` 全部 P0/安全/通道缺陷修复）

### Owned Files（仅允许修改以下路径）
- `services/biz-service/**`
- `services/notify/**`

---

### Task W1-C-1：修复 `biz-service` 规则删除/停用/更新全链路契约（契约 K2）
1. **`RuleService.java`**（`services/biz-service/src/main/java/com/hqpush/biz/application/RuleService.java`、`AlertRuleMapper.java`）：
   - `create()`：入库后显式设置 `in.setVersion(1L)` 再写 outbox，确保 `event_key = rule:{id}:v1`；
   - `update()`：SQL 改用 `UPDATE alert_rule SET ... , version = version + 1 WHERE id = #{id} AND user_id = #{userId} RETURNING version`（或先查/回填最新 `version`），用**新版本号**写入 `outbox_event`；
   - `updateStatus(userId, id, next)`：
     - 当 `next == 0`（停用）时，递增 `version` 并写入 **`RULE_DELETE`**（带完整 `market`/`symbol`/`ruleType`/`version`/`op="DELETE"`）；
     - 当 `next == 1`（复启）时，先调用 `lockUser(userId)` + `checkH5Quota(userId)`（且检查 `expire_time`），再递增 `version` 写 `RULE_UPSERT`；
   - `delete(userId, id)`：先查询 `cur`，写入**完整字段**的 `RULE_DELETE`（`version = cur.getVersion() + 1`, `market`, `symbol`, `ruleType`, `op = "DELETE"`）；
   - `validate()`：增加 `market` 白名单校验（`A_SHARE`/`HK`/`US`/`CRYPTO`）。
2. **`SubscribeService.java`**（`services/biz-service/src/main/java/com/hqpush/biz/application/SubscribeService.java`）：
   - `outboxDelete(AlertRule cur)` 写入完整字段的 `RULE_DELETE`（含 `market`/`symbol`/`ruleType`/`version = cur.getVersion() + 1`）；
   - `unsubscribe()` 补 `@Transactional`；
   - `subscribe()` 校验 `riseThreshold`/`fallThreshold` 有限数值范围并走 `RuleConditionValidator`，拒绝 `NaN`/非法 `market`；当同时传入涨跌阈值且幅值不同，用 `COMPOSITE` `any` 表达而不静默丢弃 `fallThreshold`；
   - `planOf()` 与 `RuleService.checkH5Quota()` 均检查 `user_vip.expire_time`（已过期立即按 `free` 处理）。
3. **`PrivacyService.java`**（`services/biz-service/src/main/java/com/hqpush/biz/application/PrivacyService.java:162-167`）：
   - 账号注销删除 `alert_rule` 前，先查出该用户全部活跃规则并为每条规则写入 `RULE_DELETE` outbox 事件（不要物理 `DELETE FROM outbox_event` 导致 Flink 遗留孤儿规则）。

### Task W1-C-2：修复 `OpenApiController`、`OpenApiVerifier`、`WebhookEndpointService`、`AuthController` 与 `GlobalExceptionHandler`
1. **`OpenApiController.java:125-128`**（致命二次读流）：
   - 在 `wrap()` 顶部**只读一次** `String rawBody = readBody(http);`（且限制最大 1 MiB 防 OOM），分别传给 `verifier.verify(...)` 和 `h.handle(dev, rawBody)`；
   - `wrap()` 捕获 `SubscribeService.*` 与 `IllegalArgumentException` 并记录用量状态码后再重抛，保证计量不漏。
2. **`GlobalExceptionHandler.java:103-107`**：
   - 增加捕获 `SubscribeService.NotFoundException` 返回 HTTP `404`（`code: 40401`），不再返回 500。
3. **`OpenApiVerifier.java:89-116`**：
   - 调整校验顺序：`参数/nonce 长度(<=64)校验 → 限流 → 时间窗 → HMAC 验签 → Redis SETNX nonce`（防止未鉴权恶意刷爆 Redis 内存）；
   - 将 `RateLimiter.java`、`LoginAttemptService.java`、`OpenApiVerifier.java` 中的 `INCR + EXPIRE` 统一改为原子 Redis Lua 脚本：
     ```lua
     local n = redis.call('INCR', KEYS[1])
     if n == 1 or redis.call('TTL', KEYS[1]) < 0 then
       redis.call('EXPIRE', KEYS[1], tonumber(ARGV[1]))
     end
     return n
     ```
4. **`WebhookEndpointService.java:81, 125-137, 146-183` & `DeveloperService.java:103-114` & `CommerceService.java:132-145`**：
   - 修复掩码判断：`SecretBox.mask()` 产出 `***`，更新端点仅在 `secret != null && !secret.isBlank() && !secret.contains("***")` 时覆写密钥；
   - `decryptSecret()` 失败时抛出明确 `SecretStorageUnavailableException`（fail-closed），禁止静默返回 `""` 签发空密钥签名；
   - `toView()` 与 `DeveloperController`/`OpenApiController` 对已解密明文（或固定返回 `hasSecret: true` + `"********"`）脱敏，不再对密文直接 mask 暴露 `v1:***`；
   - `DeveloperService.create()`、`WebhookEndpointService.applyFields()`、`CommerceService.bindWebhooks()` 均增加 `https://` + 禁止内网/回环/CGNAT/userinfo URL 校验；`WebhookEndpointService.create()` 加 `lockUser` 防止并发超 20 条上限。
5. **`AuthController.java:78-94` & `AuthService.java:40-52` & `BCryptHash.java:24`**：
   - `AuthController.wsToken()` 在 `hq.profile=prod` 时直接返回 HTTP `403`（`code: 40301`）；
   - `AuthController.currentUid()` 区分 `DataAccessException`（返 503）与 JWT 非法（返 401），避免 Redis 瞬断踢用户下线；
   - `AuthService.register()` 校验 `username` 格式/长度 `3..64` 并捕获 `DuplicateKeyException` 转 `409`；`BCryptHash.verify` 对 `sha256:` 分支改用 `MessageDigest.isEqual` 恒时比较并防 `password == null`。

### Task W1-C-3：修复 `notify` 全部 P0 通道、安全与可靠性 Bug
1. **修复邮件日限额形同虚设**（`services/notify/internal/application/dispatcher.go:237-272`）：
   - 在调用 `d.send(ctx, "mail", d.mail, msg, true)` 前必须显式判断 `if mailAllowed { ... } else { d.degrad.WithLabelValues("mail_quota").Inc() }`，不得把 `mailAllowed` 传给 `count` 参数导致超限仍照发！
2. **修复短信发给用户邮箱且非 JSON 模板参数**（`services/notify/internal/application/dispatcher.go`、`repository/pg_store.go`、`channel/sms.go`）：
   - 在 `PGStore` 与 `DispatchStore` 新增 `PhoneOfUser(ctx, userID) (string, error)` 查询 `"user".phone`；
   - `Dispatcher.Dispatch` 构造独立 `smsMsg`，`Recipient = phone`（若 `phone == ""` 则降级邮件，记 `sms_no_phone`），`Body` 序列化为合法 JSON（如 `{"symbol": ..., "title": ...}`）作为阿里云 `TemplateParam`；
   - `sms.go` 将 `context.Background()` 替换为入参 `ctx`，并配置带超时的 `http.Client`。
3. **修复飞书自定义机器人加签协议错误**（`services/notify/internal/channel/im.go:97-170`）：
   - **钉钉 (`dd`)**：保持毫秒 `timestamp`、`HMAC-SHA256(key=secret, msg=fmt.Sprintf("%d\n%s", tsMs, secret))`，拼在 URL query；
   - **飞书 (`feishu`)**：改为**秒级** `tsSec := time.Now().Unix()`，使用 `fmt.Sprintf("%d\n%s", tsSec, secret)` 作为 HMAC-SHA256 的 **key**、空字节 `nil` 作为 message（`mac := hmac.New(sha256.New, []byte(fmt.Sprintf("%d\n%s", tsSec, secret)))`），Base64 编码后放入 JSON body 的 `"timestamp": strconv.FormatInt(tsSec, 10)` 与 `"sign": sig` 字段（不再拼在 URL query 中）！
   - **SSRF 防护**：`im.go` 与 `webhook.go` 全部替换默认 `http.Client` 为 `secretx.SafeHTTPClient(10 * time.Second)`，并在 `im.go:parseTarget` 中调用 `secretx.ValidateBaseURL(t.URL)`。
4. **修复告警 ACK IDOR 漏洞**（契约 K3，`services/notify/internal/transport/internal_api.go:532-546`、`application/pull.go`、`repository/pg_store.go:391-405`）：
   - `/internal/alerts/ack` 强校验 `req.UserID != ""`（否则 400 `40005`）；
   - `PullService.Ack(ctx, userID, deliveryID)` → `PGStore.Ack(ctx, userID, deliveryID)` SQL 改为 `UPDATE alert_record SET status = 'ACKED' WHERE delivery_id = $1 AND user_id = $2 AND status IN ('PENDING','SENT')`。
5. **修复投递回执误改全表 & `/internal/hooks/sms` 缺鉴权 & `mail.go` 无超时 & 优雅停机**：
   - `pg_store.go:RecordDeliveryReceipt` 仅更新该收件人最近一条 `channel='mail'` 记录（子查询 `WHERE id = (SELECT id FROM notify_send_log WHERE channel = 'mail' AND recipient = $2 ORDER BY created_at DESC LIMIT 1)`）；
   - `hooks.go:/internal/hooks/sms` 补上 `authHookBody` 鉴权；
   - `mail.go` 改用 `(&tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: &tls.Config{ServerName: cfg.Host}}).DialContext(ctx, "tcp", addr)`，全路径尊重 `ctx` 与 10s 超时；
   - `notify/cmd/notify/main.go` 退出时先 `srv.Shutdown(shutdownCtx)` 再 `dispatcher.Wait()`；并将 `InsertAlertRecords` 切用 V4 新建的 `nextval('alert_record_cursor_seq')`（彻底消除 `alert_cursor_seq` 单行热点锁，同时保留单调递增）。

### W1-C 必写测试与验收命令
- `services/biz-service` 单测：
  - `RuleServiceTest`（新建/扩充）：验证 `create`/`update`/`updateStatus(0)`/`delete` 写出的 outbox 载荷均含完整字段与递增不冲突的 `version`；复启超配额被拦截；
  - `OpenApiControllerTest`（新建）：验证 `POST /open/v1/alarm/subscribe` 验签后业务侧能读到完整 JSON body；
  - `WebhookEndpointServiceTest`：验证回传 `abc***1234` 不覆盖真实密钥、解密失败抛异常不静默空签；
- `services/notify` 单测：
  - `dispatcher_test.go`：验证 `mailAllowed=false` 时不调用 `mail.Send`；短信走 `PhoneOfUser` 且 body 为合法 JSON；
  - `im_test.go`（新建）：验证飞书加签使用秒级时间戳 + body `timestamp`/`sign` 字段；验证私网/CGNAT URL 被拒绝；
  - `internal_api_test.go`：验证 `/internal/alerts/ack` 缺 `user_id` 报 400，且不同 `user_id` 无法 ACK 他人记录。

```bash
go vet ./services/notify/...
go test -race ./services/notify/...
cd services/biz-service && mvn -q test
```

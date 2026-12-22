# Wave 0 任务书：公共底座、数据库迁移与边缘安全加固

> **前提**：本波次包含 2 个完全无文件冲突的并行 Worker：`w0-foundation`（§W0-A）与 `w0-edge-hq`（§W0-B）。
> **先读**：`specs/audit-remediation-2026-12/SPEC.md` §1（硬红线）与 §2（冻结契约 K1–K5）。

---

## §W0-A：`w0-foundation`（PG/CK V4 迁移 + `packages/secretx` + `packages/kafkax`）

### Owned Files（仅允许新建或修改以下路径）
- 新建：`migrations/postgres/V4__security_and_push_fixes.sql`
- 新建：`migrations/clickhouse/V4__screener_wide_tables_ttl.sql`
- 修改：`packages/secretx/secretx.go`、`packages/secretx/secretx_test.go`
- 修改：`packages/kafkax/kafkax.go`、`packages/kafkax/balancer.go`、`packages/kafkax/balancer_test.go`、`packages/kafkax/trace_test.go`（可新增 `packages/kafkax/kafkax_test.go`）

---

### Task W0-A-1：新增 PostgreSQL V4 迁移 `migrations/postgres/V4__security_and_push_fixes.sql`
**背景**：
1. `V1__init.sql:197` 中 `api_developer_config.app_secret` 仅 `VARCHAR(128)`，而 67 字节 `sk_...` 经 AES-256-GCM 加密 + `v1:k1:` 前缀长达 133 字符，开启加密必报错；
2. `outbox_event` 缺少支撑 `ClaimPending` 的部分索引；
3. `radar_trigger_log` 缺少按时间批量清理索引；
4. `alert_rule` 需要可选 `endpoint_ids_json JSONB NULL` 支持 Wave 2 实时规则绑定多端点；
5. `alert_cursor_seq` 高并发告警入库时单行更新锁冲突严重，新增原生 `SEQUENCE` 供 Wave 3 切换。

**具体内容（严禁写顶层 `BEGIN`/`COMMIT` 或 `CONCURRENTLY`）**：
```sql
-- V4 安全加固、加密列宽扩容与推送/发件箱性能索引（PostgreSQL 18）

-- 1) api_developer_config.app_secret 扩至 VARCHAR(512)，容纳 AES-256-GCM v1: 密文（>=133 字符）
ALTER TABLE api_developer_config
  ALTER COLUMN app_secret TYPE VARCHAR(512);

-- 2) alert_rule 支持绑定多 Webhook 端点（Wave 2 推送双轨合一，默认 NULL 保持向后兼容）
ALTER TABLE alert_rule
  ADD COLUMN IF NOT EXISTS endpoint_ids_json JSONB NULL;

-- 3) outbox_event 部分索引：匹配 ClaimPending(status='PENDING' / 超时 PROCESSING) 与同聚合顺序检查
CREATE INDEX IF NOT EXISTS idx_outbox_pending_sched
  ON outbox_event (next_retry_at, created_at, id)
  WHERE status = 'PENDING';

CREATE INDEX IF NOT EXISTS idx_outbox_processing_updated
  ON outbox_event (updated_at, id)
  WHERE status = 'PROCESSING';

CREATE INDEX IF NOT EXISTS idx_outbox_agg_open
  ON outbox_event (aggregate_id, created_at, id)
  WHERE status IN ('PENDING', 'PROCESSING');

-- 4) radar_trigger_log 数据保留期清理索引
CREATE INDEX IF NOT EXISTS idx_radar_log_cleanup
  ON radar_trigger_log (triggered_at);

-- 5) alert_cursor 原生序列（避免 alert_cursor_seq 单行更新热点锁；起始值对齐现有表）
CREATE SEQUENCE IF NOT EXISTS alert_record_cursor_seq AS BIGINT START WITH 1 INCREMENT BY 1;
SELECT setval(
  'alert_record_cursor_seq',
  GREATEST(
    COALESCE((SELECT next_cursor_id FROM alert_cursor_seq WHERE id = 1), 1),
    COALESCE((SELECT MAX(cursor_id) + 1 FROM alert_record), 1)
  ),
  false
);
```

### Task W0-A-2：新增 ClickHouse V4 迁移 `migrations/clickhouse/V4__screener_wide_tables_ttl.sql`
**背景**：`stock_daily_indicator` 无 TTL、`stock_daily` 无 TTL，长期运行数据无限增长。
**具体内容**：
```sql
-- V4 选股宽表保留期治理（ClickHouse）
-- stock_daily_indicator 保留 3 年日频指标，避免无界膨胀
ALTER TABLE stock_daily_indicator
  MODIFY TTL date + INTERVAL 3 YEAR DELETE;

-- stock_daily 保留 10 年日线数据
ALTER TABLE stock_daily
  MODIFY TTL date + INTERVAL 10 YEAR DELETE;
```
> 注意：`stock_snapshot_latest` 不按 `date` 分区（仅存全市场 ~5,300 行最新快照，由 `ReplacingMergeTree(ingest_version)` 后台合并），不要对其添加错误列名的 TTL。

### Task W0-A-3：修复 `packages/secretx/secretx.go` 跨语言 Base64 兼容 + DNS Rebinding/CGNAT SSRF 防护
1. **Base64URL 解密兼容**（`secretx.go:130`）：
   - 将 `base64.URLEncoding.DecodeString(b64)` 改为：
     ```go
     blob, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(b64, "="))
     ```
   - 这样可同时解密 Go（带 `=`）、Python（带 `=`）和 Java `Base64.getUrlEncoder().withoutPadding()`（无 `=`）生成的密文。
2. **修复 `isGlobalIP` 漏拦 CGNAT `100.64.0.0/10` 及 IPv4-mapped IPv6**：
   - 新增公开函数 `IsPublicIP(ip net.IP) bool`：
     - 先处理 `if v4 := ip.To4(); v4 != nil { ip = v4 }`（防止 `::ffff:127.0.0.1` 或 `::ffff:100.100.100.200` 绕过）；
     - 拒绝 `IsLoopback()`, `IsPrivate()`, `IsLinkLocalUnicast()`, `IsLinkLocalMulticast()`, `IsMulticast()`, `IsUnspecified()`；
     - 显式拒绝 CGNAT `100.64.0.0/10`（包含阿里云元数据 `100.100.100.200`）、保留段 `0.0.0.0/8`、`192.0.0.0/24`、`198.18.0.0/15`（基准测试网）、`240.0.0.0/4`（保留/广播）。
   - `ValidateBaseURL` 校验 URL 时：
     - 拒绝 `u.User != nil`（禁止 `https://user:pass@host` 凭据注入）；
     - 拒绝纯整数/十六进制/八进制 IP 变形主机名（如全数字 `2130706433`、`0x7f000001`、`0177.0.0.1`）；
     - 保留原有 `localhost` / `.localhost` / `.local` / `.internal` 拒绝规则。
3. **新增 `SafeDialContext` 与 `SafeHTTPClient`**：
   - 新增 `SafeDialContext(base *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error)`：
     - 拆分 `host, port, err := net.SplitHostPort(addr)`；
     - 调用 `net.DefaultResolver.LookupIPAddr(ctx, host)` 解析全部 IP；
     - 遍历校验**每一个**解析出的 IP 都必须满足 `IsPublicIP(ipAddr.IP)`，任一不满足立即返回 `ErrSecret`；
     - 仅使用通过校验的字面量 `net.JoinHostPort(ipAddr.IP.String(), port)` 调用 `base.DialContext` 发起连接（彻底杜绝 TOCTOU DNS Rebinding）。
   - 新增 `SafeHTTPClient(timeout time.Duration) *http.Client`：
     - 使用上述 `SafeDialContext` 构造独立 `http.Transport`（含合理 `MaxIdleConns: 100`, `MaxIdleConnsPerHost: 20`, `IdleConnTimeout: 90 * time.Second`, `TLSHandshakeTimeout: 5 * time.Second`）；
     - 设置 `CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }`。
4. **必写测试**（`packages/secretx/secretx_test.go`）：
   - `TestDecryptUnpaddedBase64`：构造无 `=` 填充的 `v1:k1:...` 密文（67 字节 `sk_` 明文），断言 `Decrypt` 成功；
   - `TestIsPublicIP_BlocksCGNATAndMappedV6`：断言 `100.100.100.200`、`100.64.0.1`、`::ffff:127.0.0.1`、`::ffff:100.100.100.200`、`169.254.169.254`、`10.0.0.1` 全部返回 `false`，`8.8.8.8` 返回 `true`；
   - `TestValidateBaseURL_RejectsNumericIPAndUserinfo`：断言 `https://2130706433`、`https://0x7f000001`、`https://user:pass@example.com` 被拒；
   - `TestSafeDialContext_BlocksLocalhost`：对 `localhost:443` 或 `127.0.0.1:443` 调用返回 `ErrSecret`。

### Task W0-A-4：修复 `packages/kafkax` 3 处缺陷
1. **`DeadLetter` 丢失全部原始头 + 空指针风险**（`packages/kafkax/kafkax.go:173-185`）：
   - 将 `append(orig.Headers[:0:0], ...)` 改为 `append(orig.Headers[:len(orig.Headers):len(orig.Headers)], ...)`，保留原有 `x-trace-id`/`traceparent` 等全部头；
   - 增加 `reason == nil` 防护（安全取 `reasonStr = "unknown"`）与 `k.log == nil` 防护。
2. **`NewSlotReader` 忽略 `startOffset` 且 `First` 死字段**（`packages/kafkax/kafkax.go:192, 215-225`）：
   - 删除未使用的 `ReaderConfig.First` 字段（先 grep 全仓确认无调用方引用，若有则保留注释）；
   - `NewSlotReader(cfg ReaderConfig, startOffset int64) (*kafka.Reader, error)`：按 `startOffset` 调用 `r.SetOffset(startOffset)`（若调用方传 `< 0` 如 `kafka.LastOffset`/`kafka.FirstOffset` 同样生效；注意先检查全仓 `NewSlotReader` 调用点确认签名是否破坏编译——若无调用方则直接返回 `(*kafka.Reader, error)`，若有调用方则保持兼容或同步说明）。
3. **`traceHeaders` 切片复用隐患与 `PublishProtoBatch` 重复计算**（`packages/kafkax/kafkax.go:84, 127, 134`）：
   - `traceHeaders` 使用 `out := make([]kafka.Header, len(hdrs), len(hdrs)+2)` 复制后再 append，绝不修改调用方切片；
   - `PublishProtoBatch` 在循环外调用一次 `baseHdrs := traceHeaders(ctx, nil)`；
   - `traceparent` 采样标志尊重 `sc.TraceFlags().String()`（如 `01`/`00`）。
4. **`SlotAwareBalancer` 判定条件收紧**（`packages/kafkax/balancer.go:19-31`）：
   - 仅当 `msg.Topic == contract.TopicWsPush`（且解析出的 `slot < len(partitions)`）时做直达分区路由；其他 topic 走 FNV-1a 哈希。
   - 同步更新 `packages/kafkax/balancer_test.go` 断言非 `ws_push` 的 64 分区 topic 使用纯数字 key 不会误落入固定槽位，而 `ws_push` topic 正确路由。

### W0-A 验收命令
```bash
python3 scripts/migrate/verify_migrations.py
go vet ./packages/secretx/... ./packages/kafkax/...
go test -race ./packages/secretx/... ./packages/kafkax/...
```

---

## §W0-B：`w0-edge-hq`（APISIX 安全加固 + Docker Compose 端口收敛 + `hq-gateway` 加固）

### Owned Files（仅允许修改以下路径）
- `deploy/apisix/apisix.yaml`
- `deploy/k8s/50-edge/apisix-routes.yaml`
- `deploy/docker-compose.yml`
- `services/hq-gateway/**`

---

### Task W0-B-1：修复 APISIX `X-User-Id` 伪造漏洞 + 鉴权与路由缺口
1. **删除 `args.token` 未验签回落**（`deploy/apisix/apisix.yaml:155-193` 及 `383-426`；`deploy/k8s/50-edge/apisix-routes.yaml:124-170`）：
   - 现网漏洞：`jwt-auth` 可从 `?jwt=` 或裸 `Authorization: <jwt>` 验签，而 `serverless-post-function` 没匹配到 `Bearer ` 时去读未验签的 `args.token` 注入 `X-User-Id`！
   - **修复方案**：
     - 给所有带 `jwt-auth` 的路由显式配置 `jwt-auth: { header: "Authorization", query: "jwt", hide_credentials: false }`（或与 `serverless-post-function` 保持**完全一致**的取 token 顺序）：
       1. 先取 `ngx.var.http_authorization`：若匹配 `^[Bb]earer%s+(.+)$` 取捕获组，否则取整串（与 APISIX `jwt-auth` 默认行为一致）；
       2. 若无 `Authorization` 头，再取 `ngx.req.get_uri_args().jwt`（**绝对禁止读取 `args.token`**！）；
       3. 若仍无，取 `ngx.var.cookie_jwt`；
     - 在 `serverless-post-function` 中**强制校验 `obj.typ == "access"`**：若 `obj.typ` 存在且不为 `"access"`（例如拿 `refresh` token 混充），直接 `return 401` 拦截请求（`ngx.status = 401; ngx.say('{"code":40101,"msg":"access token required"}'); return ngx.exit(401)`），不再放行到上游 `ai-query`。
2. **修复 `/api/v1/admin` 精确路径与 K8s 路由漏配**：
   - `deploy/apisix/apisix.yaml` 与 `deploy/k8s/50-edge/apisix-routes.yaml` 中 admin 403 阻断路由 `uris` 改为 `["/api/v1/admin", "/api/v1/admin/*"]`；
   - `deploy/k8s/50-edge/apisix-routes.yaml` 补齐：
     - `/internal/*` 与 `/internal` 显式 403 阻断路由；
     - `/ai/*` 路由（与 `apisix.yaml` 对齐：重写 `^/ai/(.*)$` → `/api/v1/ai/$1`，挂 `jwt-auth` + 修复后的 `serverless-post-function` + `limit-count` 30/min，指向 `ai-query` 上游）；
     - 为 `/api/v1/auth/ws-token` 路由增加 `limit-count`（如 20 次/60s，与 `apisix.yaml` 同步补齐）。
3. **收敛 `deploy/docker-compose.yml` 运维端口绑定**：
   - 将非公网边缘服务的端口映射（Flink UI `23006`、Prometheus `23007`、Grafana `23008`、Alertmanager `23009`、Kafka Exporter `23033`、OTel `23034/23035`、Tempo `23036`、Loki `23037`、Alloy `23038`、Blackbox `23039`、Node Exporter `23042`）统一加 `127.0.0.1:` 前缀，防止宿主机公网暴露管理面与 `docker.sock`。

### Task W0-B-2：加固 `services/hq-gateway`
1. **`POST /ingest/ticks` 增加鉴权、限流与正确 413 响应**（`services/hq-gateway/internal/transport/http.go:22-50`、`internal/config/config.go`、`cmd/hq-gateway/main.go`）：
   - 新增配置项 `IngestToken`（环境变量 `HQ_GATEWAY_INGEST_TOKEN`，未配时默认复用 `HQ_GATEWAY_INTERNAL_TOKEN`）；
   - `POST /ingest/ticks` 校验 `X-Internal-Token`（恒时比较 `subtle.ConstantTimeCompare`）；`HQ_PROFILE=prod` 下若 `InternalToken` 为空或默认值则 fail-fast（同时修正 `main.go:31` 传给 `configx.GuardProd` 的错误环境变量名 `"HQG_INTERNAL_TOKEN"` → `"HQ_GATEWAY_INTERNAL_TOKEN"`）；
   - 将 `io.LimitReader` 替换为 `http.MaxBytesReader(c.Writer, c.Request.Body, int64(maxBatch)*512)`，捕获 `*http.MaxBytesError` 返回 HTTP `413` + `{code: 41301, msg: "payload too large"}`；
   - 增加轻量令牌桶限流（例如每秒最大批次 `HQ_GATEWAY_INGEST_RPS`，默认 200，超限返回 HTTP `429`）。
2. **修复 `domain/tick.go` 漏检 `NaN`/`Inf` 与非法 `Market`**（`services/hq-gateway/internal/domain/tick.go:59-72`）：
   - `Validate()` 对 `LastPrice`、`Open`、`High`、`Low`、`PreClose`、`Volume`、`Amount` 校验 `!math.IsNaN(v) && !math.IsInf(v, 0)`；
   - 校验 `t.Market` 属于合法枚举（`hqv1.Market_name[int32(t.Market)] != "" && t.Market != hqv1.Market_MARKET_UNSPECIFIED`）。
3. **修复东财镜像永久粘滞与重定向绕过**（`services/hq-gateway/internal/source/eastmoney/client.go`、`poller.go`）：
   - 将 `c.active` 改为 `atomic.Int32`，新增 `fallbackSince atomic.Int64`；当处于备源（`active != 0`）超过 `5 * time.Minute` 时，尝试探活主域 `hosts[0]`，成功则切回 `active = 0` 并记录日志；
   - 为东财 `http.Client` 配置 `CheckRedirect`，若跳转目标 host 不在 `allowedHosts` 白名单内返回错误禁止跳转；
   - 修复 `poller.go:51` 退避抖动超帽：叠加抖动后若 `> max` 则截断为 `max`。
4. **修复 `/readyz` 与优雅退出竞态**（`services/hq-gateway/cmd/hq-gateway/main.go`）：
   - `/readyz` 检查 `kafkaBreaker.State() != resilience.StateOpen`；
   - 用 `sync.WaitGroup` 管理内置源（`sim`/`eastmoney`）goroutine，退出顺序改为：`cancel()` → `srv.Shutdown()` → `wg.Wait()` → `writer.Close()`。
5. **必写测试**：
   - `services/hq-gateway/internal/domain/tick_test.go`：覆盖 `NaN`/`+Inf`/非法 `Market` 被 `Validate()` 拒绝；
   - `services/hq-gateway/internal/transport/http_test.go`（新建）：覆盖 `/ingest/ticks` 无 token 401、正确 token 200、超大 body 413；
   - `services/hq-gateway/internal/source/eastmoney/client_test.go`：覆盖备源超时后自动探活回切主域、拒绝跳转到白名单外域名。

### W0-B 验收命令
```bash
go vet ./services/hq-gateway/...
go test -race ./services/hq-gateway/...
python3 -c "import yaml; yaml.safe_load(open('deploy/apisix/apisix.yaml')); list(yaml.safe_load_all(open('deploy/k8s/50-edge/apisix-routes.yaml'))); print('YAML OK')"
```

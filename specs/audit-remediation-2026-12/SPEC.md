# Spec：hq-push-gate 全栈审核整改与 AI 查询 / 实时推送加固计划（Swarm 并行执行版）

> **目标执行模型**：`deepseekv4.1flash 1214`（Swarm Coordinator + 多 Worker 并行）
> **适用仓库**：`hq-push-gate`（基准提交 `e4456f7`）
> **设计原则**：零歧义、零文件写冲突、契约前置冻结、硬门禁逐波次验收

---

## 1. 给 Coordinator 与 Worker 的硬红线（MUST FOLLOW）

1. **禁止擅自修改冻结契约**：不得破坏 `proto/hq/v1/*.proto` 现有字段编号、Kafka Topic 名称、REST 信封 `{code, msg, data}` 与既有对外 API 兼容语义。若确需新增可选字段，必须后向兼容并执行 `make proto-gen && scripts/sync-proto.sh`。
2. **禁止越权改文件**：每个 Worker **只能修改本切片 `Owned Files` 白名单内的文件**。发现白名单外文件需要修改时，立即停止该子项并在汇报中注明，由 Coordinator 协调处理，绝不越界写文件。
3. **数据库迁移红线**（[verify_migrations.py](../../scripts/migrate/verify_migrations.py) 强制校验）：
   - 文件名严格遵守 `V{n}__{lowercase_slug}.sql`，版本号必须连续递增（当前 PG 与 CK 均为 `V1..V3`，本次均为 `V4`）；
   - PG 迁移禁止 MySQL 方言（`AUTO_INCREMENT` / `IFNULL` / 反引号 / `ON DUPLICATE KEY`）；
   - PG 迁移禁止顶层 `BEGIN;` / `COMMIT;` / `ROLLBACK;` 与 `CONCURRENTLY`（`apply.sh` 已用 `--single-transaction` 包裹）。
4. **安全与测试红线**：
   - 源码与测试中禁止硬编码任何真实密钥或绕过 prod 门禁；
   - 禁止删除或弱化既有单测断言来“骗过”CI；
   - 每个 Worker 交付前必须运行本切片指定的验证命令，并在汇报中贴出实际退出码与通过摘要。
5. **模型防漂移守则（针对 Flash 档模型）**：
   - 先用只读工具读取目标文件**完整相关函数**后再编辑，禁止凭记忆猜测行号或符号名；
   - 每个编号任务（如 `T1-A-1`）逐项完成后打钩，不得漏做“小项”；
   - 若单测失败，必须查清根因并全部修绿再汇报，禁止留 `TODO` 占位符。

---

## 2. 跨服务冻结契约（Wave 0 前确定，所有 Worker 必须严格遵守）

为保证多 Worker 并行不产生跨语言/跨服务不兼容，以下 5 项接口与格式在启动前冻结：

### 契约 K1：Java `SecretBox` ↔ Go `secretx` ↔ Python `secrets.py` 密文互操作
- **密文格式**：`v1:<kid>:<base64url(nonce_12B || ciphertext || tag_16B)>`，AAD 固定为 `[]byte(kid)`。
- **Base64URL 兼容规则**：
  - 加密输出保持现有格式（Go/Python 可带 `=`，Java 可不带 `=`）；
  - **所有语言解密端统一兼容带 `=` 与不带 `=` 填充**（Go `secretx.Decrypt` 改为 `strings.TrimRight(b64, "=")` 后走 `base64.RawURLEncoding.DecodeString`）。
- **数据库列宽**：`V4__security_and_push_fixes.sql` 将 `api_developer_config.app_secret` 扩为 `VARCHAR(512)`。

### 契约 K2：`RULE_UPSERT` / `RULE_DELETE` Outbox JSON 载荷规范
- 所有写入 `outbox_event` 的规则事件（无论 `UPSERT` 还是 `DELETE`）**必须**包含完整字段：
  ```json
  {
    "ruleId": "<uuid>",
    "version": 2,
    "op": "UPSERT | DELETE",
    "market": "A_SHARE",
    "symbol": "600519",
    "ruleType": "PRICE_ABOVE",
    "condition": "{...}",
    "cooldownSec": 60
  }
  ```
- `event_key` 严格为 `rule:{ruleId}:v{newVersion}`，其中 `newVersion` 必须来自 PostgreSQL `UPDATE ... SET version = version + 1 ... RETURNING version`（新建为 `1`）。
- 兼容兜底：`outbox-publisher` 对历史已入库的 `op == "DELETE"` 缺失 `market`/`ruleType` 场景放宽枚举校验（透传 `ruleId` + `version` + `op`），但新写入方一律写全量字段。

### 契约 K3：`notify` 内部告警 ACK 接口防 IDOR
- `POST /internal/alerts/ack` 请求体：`{"delivery_id": "...", "user_id": "..."}`。
- `user_id` 必填（非空校验，缺省返回 HTTP 400 `code: 40005`）；PG SQL 强制带 `AND user_id = $2`。
- `ws-gateway` 的 `AckForwarder` 与 `biz-service` 的 `AlertProxyService` 必须均传递 `user_id`。

### 契约 K4：出站 SSRF 防护统一函数
- Go 侧在 `packages/secretx` 提供 `SafeHTTPClient(timeout time.Duration) *http.Client` 与 `SafeDialContext(base *net.Dialer) func(context.Context, string, string) (net.Conn, error)`：
  - 禁止自动跟随重定向（`http.ErrUseLastResponse`）；
  - 拨号前解析 DNS，对每个目标 IP 执行 `IsPublicIP(ip)` 校验，**拒绝**回环 (`127/8`, `::1`)、私网 (`10/8`, `172.16/12`, `192.168/16`, `fc00::/7`)、链路本地 (`169.254/16`, `fe80::/10`)、CGNAT/云元数据 (`100.64.0.0/10`，含阿里云 `100.100.100.200`)、组播、未指定地址及 IPv4-mapped IPv6 内网地址；
  - `notify` 的 `webhook.go`、`im.go` 全部切换使用 `secretx.SafeHTTPClient(10 * time.Second)`。

### 契约 K5：`notify` 多端点统一推送契约（Wave 2）
- PG `V4__security_and_push_fixes.sql` 为 `alert_rule` 新增可选列 `endpoint_ids_json JSONB NULL`（默认值 `NULL`）。
- `notify` `Dispatcher` 读取 `user_webhook_endpoint`（`enabled = 1`）：
  - 若规则指定 `endpoint_ids_json` 非空，仅推送命中的已启用端点；
  - 否则若 `preferOverride == "webhook"` 或开发者开启 `webhook`，推送用户全部已启用 `user_webhook_endpoint`（兼容回退 `api_developer_config.hook_url`）。
- `notify` 新增内部异步/可靠投递入口或复用 `POST /internal/v1/hooks/radar` 并强制经过 `CircuitBreaker` + 3 次退避重试 + 写 `notify_send_log`。

---

## 3. Swarm 并行拓扑与 4-Wave 执行编排

```mermaid
flowchart LR
  subgraph Wave0["Wave 0: 公共底座与边缘安全 (2 并行)"]
    W0A["W0-A: shared-crypto-mig\nPG/CK V4 + secretx + kafkax"]
    W0B["W0-B: edge-hq-sec\nAPISIX + Compose + hq-gateway"]
  end

  subgraph Wave1["Wave 1: 核心 P0 止血 (3 并行)"]
    W1A["W1-A: ai-query-core\n宽表/POST/缓存/配额/飞轮"]
    W1B["W1-B: ws-quote-push\nPanic/死锁/饿死/路由/租约"]
    W1C["W1-C: biz-notify-p0\n删规则/OpenAPI/加密/通道/IDOR"]
  end

  subgraph Wave2["Wave 2: 架构收敛与前端 (4 并行)"]
    W2A["W2-A: push-unification\n多端点合一 + 策略雷达重构"]
    W2B["W2-B: outbox-ingest-kline\nOutbox/Ingest/KlineService"]
    W2C["W2-C: frontend-ws-ui\nws.ts + Screener + Hooks"]
    W2D["W2-D: ops-cron-lite\nK8s CronJob + Lite + 运维文档"]
  end

  subgraph Wave3["Wave 3: 规模化与集成测试 (3 并行)"]
    W3A["W3-A: flink-refactor\nKeyedCoProcess + K线乱序 + once"]
    W3B["W3-B: ws-scale-opt\n分片Hub/MGET复核/Ack池/内存"]
    W3C["W3-C: integration-tests\n跨语言与核心链路测试补全"]
  end

  W0A --> W1A
  W0A --> W1B
  W0A --> W1C
  W0B --> W1A
  W1A --> W2A
  W1C --> W2A
  W1C --> W2B
  W1B --> W2C
  W1A --> W2C
  W0A --> W2D
  W0B --> W2D
  W2A --> W3A
  W2B --> W3A
  W1B --> W3B
  W3A --> W3C
  W3B --> W3C
```

### Worker 切片与严格文件所有权总表

| Wave | Worker 名 | 任务书文件 | 严格文件所有权白名单（禁止越界） | 必跑验收命令 |
|---|---|---|---|---|
| **Wave 0** | `w0-foundation` | [wave0-foundation.md](./wave0-foundation.md) §W0-A | `migrations/postgres/V4__*.sql`, `migrations/clickhouse/V4__*.sql`, `packages/secretx/**`, `packages/kafkax/**` | `python3 scripts/migrate/verify_migrations.py && go test ./packages/secretx/... ./packages/kafkax/...` |
| **Wave 0** | `w0-edge-hq` | [wave0-foundation.md](./wave0-foundation.md) §W0-B | `deploy/apisix/**`, `deploy/k8s/50-edge/**`, `deploy/docker-compose.yml`, `services/hq-gateway/**` | `go test -race ./services/hq-gateway/... && go vet ./services/hq-gateway/...` |
| **Wave 1** | `w1-ai-query` | [wave1-p0-blockers.md](./wave1-p0-blockers.md) §W1-A | `ai-query/**` | `cd ai-query && pytest -q` |
| **Wave 1** | `w1-ws-quote` | [wave1-p0-blockers.md](./wave1-p0-blockers.md) §W1-B | `services/ws-gateway/**`, `services/quote-push/**`, `packages/contract/wsproto/**` | `go test -race ./services/ws-gateway/... ./services/quote-push/... ./packages/contract/wsproto/...` |
| **Wave 1** | `w1-biz-notify` | [wave1-p0-blockers.md](./wave1-p0-blockers.md) §W1-C | `services/biz-service/**`, `services/notify/**` | `go test -race ./services/notify/... && cd services/biz-service && mvn -q test` |
| **Wave 2** | `w2-push-unify` | [wave2-convergence.md](./wave2-convergence.md) §W2-A | `services/notify/**`, `services/biz-service/.../(BizApplication|StrategyRadar*|WebhookEndpoint*|RadarController|WebhookEndpointController|CommerceService|RuleService|AlertRule|AlertRuleMapper|RetentionScheduler|RetentionService)*` | `go test -race ./services/notify/... && cd services/biz-service && mvn -q test` |
| **Wave 2** | `w2-data-pipe` | [wave2-convergence.md](./wave2-convergence.md) §W2-B | `services/outbox-publisher/**`, `services/ingest-worker/**`, `services/biz-service/.../(KlineService*|QuoteService*|QuoteController*|ClickHouseConfig*|AlertProxyService*)*` | `go test -race ./services/outbox-publisher/... ./services/ingest-worker/... && cd services/biz-service && mvn -q test` |
| **Wave 2** | `w2-frontend` | [wave2-convergence.md](./wave2-convergence.md) §W2-C | `packages/api-client/**`, `packages/web-core/**`, `apps/pc-web/**`, `apps/h5/**` | `npm run check && npm run typecheck && npm test` |
| **Wave 2** | `w2-ops-cron` | [wave2-convergence.md](./wave2-convergence.md) §W2-D | `deploy/k8s/30-jobs/**`, `deploy/docker-compose.lite.yml`, `deploy/clickhouse/**`, `deploy/LITE-单机轻量部署指南.md` | `python3 scripts/security/check-k8s-hardening.py && python3 scripts/migrate/verify_migrations.py` |
| **Wave 3** | `w3-flink` | [wave3-scale-flink.md](./wave3-scale-flink.md) §W3-A | `flink/**`, `services/biz-service/.../(RuleConditionValidator*|RuleService*|SubscribeService*)*`, `services/notify/internal/application/inbox.go`, `services/notify/internal/repository/pg_store.go` | `cd flink && mvn -q test && cd ../services/biz-service && mvn -q test && cd ../.. && go test -race ./services/notify/...` |
| **Wave 3** | `w3-ws-scale` | [wave3-scale-flink.md](./wave3-scale-flink.md) §W3-B | `services/ws-gateway/**`, `services/biz-service/.../VipCache.java` | `go test -race ./services/ws-gateway/... && cd services/biz-service && mvn -q test -Dtest=VipCacheTest` |
| **Wave 3** | `w3-tests` | [wave3-scale-flink.md](./wave3-scale-flink.md) §W3-C | 仅在 W3-A/W3-B 合并后执行；新增跨语言/端到端单测文件 | 全量四门禁（见 §4） |

> **Workspace 模式要求**：所有同波次并行编写代码的 Worker 必须使用隔离工作区（`workspace: "share"`），每个 Wave 结束后由 Coordinator 按顺序 merge/cherry-pick 回主工作区并跑通门禁，再启动下一个 Wave！

---

## 4. Coordinator 逐波次门禁（Wave Gates）

每个 Wave 所有 Worker 报告完成后，Coordinator 必须执行合入并运行以下全量门禁，**全绿后才可进入下一 Wave**：

- **Gate 0（Wave 0 结束）**：
  ```bash
  make release-check && go vet ./packages/... ./services/hq-gateway/... && go test -race ./packages/... ./services/hq-gateway/...
  ```
- **Gate 1（Wave 1 结束）**：
  ```bash
  make check
  (cd ai-query && pytest -q)
  (cd services/biz-service && mvn -q test)
  ```
- **Gate 2（Wave 2 结束）**：
  ```bash
  make check
  (cd ai-query && pytest -q)
  (cd services/biz-service && mvn -q test)
  npm run check && npm run typecheck && npm test
  ```
- **Gate 3（Wave 3 结束 / 最终验收）**：
  ```bash
  make check
  (cd ai-query && pytest -q)
  (cd services/biz-service && mvn -q test)
  (cd flink && mvn -q test)
  npm run check && npm run typecheck && npm test
  ```

---

## 5. 给 Swarm Coordinator 的直接派发模板

Coordinator 在收到本 Spec 后，可按如下节奏驱动 `deepseekv4.1flash 1214` workers：

1. **派发 Wave 0**：同时 spawn `w0-foundation` 和 `w0-edge-hq`（`workspace: "share"`），brief 写明：
   > "阅读 `specs/audit-remediation-2026-12/SPEC.md` §1-§2 和 `specs/audit-remediation-2026-12/wave0-foundation.md` 中你的章节，严格只在 Owned Files 内修改，逐项实现全部要求并补齐测试，跑通验收命令后贴出结果并汇报改动文件列表。"
2. **合入 Wave 0 → 跑 Gate 0 → 确认全绿**。
3. **派发 Wave 1**：同时 spawn `w1-ai-query`、`w1-ws-quote`、`w1-biz-notify`（`workspace: "share"`），分别指向 `wave1-p0-blockers.md` 对应章节。
4. **合入 Wave 1 → 跑 Gate 1 → 确认全绿**。
5. **派发 Wave 2**：同时 spawn `w2-push-unify`、`w2-data-pipe`、`w2-frontend`、`w2-ops-cron`（`workspace: "share"`），分别指向 `wave2-convergence.md` 对应章节。
6. **合入 Wave 2 → 跑 Gate 2 → 确认全绿**。
7. **派发 Wave 3**：先并行 spawn `w3-flink` 和 `w3-ws-scale`（`workspace: "share"`），合入后再启动 `w3-tests` 补齐跨模块集成测试并跑通最终 **Gate 3**。

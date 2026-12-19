# 合规与隐私：脱敏、数据导出/注销、保留期与 TTL

> 覆盖 docs/13 §四「合规与隐私」在 biz-service 与迁移层的落地；关联 runtime 范围（notify/ai-query）已在文末列明。

## 1. 日志与联系方式脱敏

- `biz-service` 提供 `PiiMasker`（`services/biz-service/src/main/java/com/hqpush/biz/application/PiiMasker.java`）：
  - 手机号：`138****8000`（保留前 3 后 4；短号仅保留末 2 位）；
  - 邮箱：`a***@example.com`（本地部分首字符 + 域名）；
  - `mask(value)` 自动识别邮箱/数字并脱敏。
- 已在用户绑定日志中使用（`CommerceService.bindEmail/bindPhone` 仅打印掩码值）；任何新增日志/错误信息禁止打印完整手机号/邮箱、口令、token、app_secret。
- 结构化日志：`logback-spring.xml` 使用 `JsonLogEncoder` 输出单行 JSON（`@timestamp/level/logger/thread/message/trace_id/exception`，`trace_id` 自动取自 `TraceFilter` 写入的 MDC），与 Go/Python JSON 日志及 trace 链路对齐（docs/13 §三 日志缺口收口）。
- 数据库存储：`user.phone/email` 目前仍为明文列（唯一索引/登录查询需要）；对外导出/接口返回按场景脱敏，后续如需密文列需索引/检索方案另行迁移。
- **notify 侧（runtime）**：回调/渠道错误日志需使用同等脱敏（已通过 board 上报 @runtime；biz-service 不可跨服务编辑）。

## 2. 账号数据导出（`GET /api/v1/me/export`）

- 鉴权：`Authorization: Bearer <access token>`（服务内校验 + 账号未注销）；仅返回当前 `uid` 自己的数据。
- 返回信封 `{code:0,msg:"ok",data:{...}}`，包含 biz-service 所属表数据：
  - `user`（id/username/email/phone/role/status/created_at，**不含 password_hash**）
  - `alert_rules`、`watch_groups`、`watch_group_items`
  - `user_vip`（不含钉钉/飞书 webhook URL 中的 token）
  - `webhook_endpoints`（不含 secret 密文/明文）
  - `developer_config`（不含 app_secret）
  - `open_usage_log`（最近 1000 条）
  - `strategy_radars`、`radar_trigger_logs`（最近 1000 条）
  - `admin_audit_log`（target 为该用户的记录）
  - `notify`：调用 notify `GET /internal/v1/users/{uid}/export` 聚合 `notify_send_logs` / `alert_records`（X-Internal-Token 鉴权）；ai-query 确认无 uid 关联持久 PII，无需聚合
- 示例：
  ```bash
  curl -H "Authorization: Bearer $ACCESS" https://<host>/api/v1/me/export
  ```
- 跨服务（notify/ai-query）数据：notify 内部端点已就绪并在 `PrivacyService` 接线——`GET /internal/v1/users/{uid}/export`、`DELETE /internal/v1/users/{uid}/data`（runtime `docs/ops/user-data.md`，X-Internal-Token 鉴权）；ai-query 无 uid 关联持久 PII（仅匿名 few-shot 语料/计数型配额键）。
- 可用性策略：`hq.privacy.notify-required`（env `HQ_PRIVACY_NOTIFY_REQUIRED`）为空时 prod 默认 true（notify 不可用则 503 `50300`，本地不产生半删除）、dev 默认 false（日志 warn，导出带 `notify_error`，删除继续本地清理）；可显式 true/false 覆盖。

## 3. 账号注销（`DELETE /api/v1/me/account`，兼容 `POST /api/v1/me/account/delete`）

- 鉴权同上；事务内按依赖顺序删除：
  1. `open_usage_log`（按 `api_developer_config.access_key`）
  2. `outbox_event`（`aggregate_id` 属于该用户 `alert_rule`）
  3. `radar_trigger_log`、`strategy_radar`
  4. `alert_rule`
  5. `watch_group_item`（按 `watch_group` 关联）、`watch_group`
  6. `user_webhook_endpoint`、`api_developer_config`、`user_vip`
  7. `"user"` 主记录
- 事务提交后（`afterCommit`）吊销身份：删除 Redis `refresh:{uid}`、写 `auth:deleted:{uid}` 墓碑（TTL=access 2h，使已签发 access 立即失效）、清除 `user_vip:{uid}` 缓存。
- 返回 `deleted_rows` 各表行数与 `notify.deleted`（notify 侧两表行数；降级时 `notify_error`）；用户不存在返回 404 `40401`。
- **保留例外**：`admin_audit_log` 作为管理员操作审计按合规留存（不随用户注销删除，含 `operator/action/target_id/detail`，建议按内部审计保留期另行归档清理）。
- notify/ai-query 侧：需由 runtime 同步删除（`alert_record`、`notify_send_log`、LLM 用量/对话留痕等）；在跨服务删除接口落地前，运维可按 `docs/ops/compliance-privacy.md` 的 uid 清单人工执行，或后续切换为事件驱动（outbox `USER_DELETED`）。

## 4. 数据保留与 TTL 清理

| 数据 | 位置 | 清理方式 | 默认保留 |
|---|---|---|---|
| `alert_record` | PostgreSQL | `RetentionScheduler`（biz-service，每小时第 23 分，Redis 锁 `lock:retention:alert_record`）分批物理删除 `trigger_at < now() - retention` | `72h`（`HQ_ALERT_RECORD_RETENTION_HOURS`，`HQ_RETENTION_BATCH_LIMIT=1000`，`HQ_RETENTION_MAX_BATCHES=20`） |
| `alert_record` 状态标记 | notify | notify `ExpireStale` 按 72h 标 `EXPIRED`；runtime 另清理终态行（`status IN ('ACKED','EXPIRED')`，幂等重复，与 biz 清理兼容） | 72h |
| `notify_send_log` | notify（runtime） | 现有 `CleanupSendLogsBefore` 分批删除 | 90 天 |
| `outbox_event` | outbox-publisher（runtime） | 现有清理任务 | 7 天 |
| `tick_local` | ClickHouse | 建表 TTL `+ INTERVAL 12 MONTH` | 12 个月 |
| `alert_event_detail` | Doris | `migrations/doris/V2__alert_event_detail_ttl.sql`：按天动态分区（`start=-90,end=3`）自动淘汰 | 90 天 |

- PostgreSQL 迁移：`migrations/postgres/V3__security_privacy_retention.sql` 仅新增幂等索引（`alert_record(trigger_at)`、`open_usage_log(created_at)`、`user(role)`）；`scripts/migrate/apply.sh` 按版本号/checksum 自动登记 `schema_migrations`，`verify_migrations.py` 无需改动（已验证 V1/V2/V3 在 PG 18 空库顺序执行成功且索引存在）。
- Doris 迁移需维护窗口手工执行（Doris 非分区表不能原地改动态分区）：`alert_event_detail_v2` 新表动态分区 → 回灌存量 → `RENAME` 切换 → 核验后 `DROP TABLE alert_event_detail_legacy;`；`migrations/doris` 不在 `apply.sh` 自动范围。
- 建议后续：Doris 归档表保留 90 天与下游报表/合规留存对齐；事件/告警明细如需更长保留应落对象存储冷归档。

## 5. 跨服务状态（已协同完成）

- @runtime（notify）：已落地回调/错误日志脱敏（`packages/obs/privacy.go`）、`alert_record` 终态清理、每日短信/邮件默认非零额度、用户数据导出/删除内部端点（`docs/ops/user-data.md`）；biz-service 已在 `/api/v1/me/export` 与注销流程调用。
- @runtime（ai-query）：可信代理 XFF + 按用户 LLM 日配额（`X-User-Id` / JWT uid）已落地；无 uid 关联持久 PII，无需导出/删除。
- legacy 明文 `api_developer_config.app_secret`：notify 已 fail-closed 拒绝；切流前调用 `POST /api/v1/admin/secrets/backfill` 回填为 `v1:` 密文（见 `docs/ops/secrets-rotation.md` §5）。

# 合规与隐私：脱敏、数据导出/注销、保留期与 TTL

> 覆盖 docs/13 §四「合规与隐私」在 biz-service 与迁移层的落地；关联 runtime 范围（notify/ai-query）已在文末列明。

## 1. 日志与联系方式脱敏

- `biz-service` 提供 `PiiMasker`（`services/biz-service/src/main/java/com/hqpush/biz/application/PiiMasker.java`）：
  - 手机号：`138****8000`（保留前 3 后 4；短号仅保留末 2 位）；
  - 邮箱：`a***@example.com`（本地部分首字符 + 域名）；
  - `mask(value)` 自动识别邮箱/数字并脱敏。
- 已在用户绑定日志中使用（`CommerceService.bindEmail/bindPhone` 仅打印掩码值）；任何新增日志/错误信息禁止打印完整手机号/邮箱、口令、token、app_secret。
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
- 示例：
  ```bash
  curl -H "Authorization: Bearer $ACCESS" https://<host>/api/v1/me/export
  ```
- 跨服务（notify/ai-query）数据：已上报 @runtime 提供内部导出/删除接口，或将 `user_id` 维度数据（`alert_record`、`notify_send_log`、回调/LLM 留痕）纳入同一导出/注销流程；本仓库待 runtime 落地后由 `PrivacyService` 聚合或在网关侧编排。`docs/ops/compliance-privacy.md` 作为契约记录：内部接口建议 `GET/DELETE /internal/users/{uid}/data`（X-Internal-Token 鉴权）。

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
- 返回 `deleted_rows` 各表行数；用户不存在返回 404 `40401`。
- **保留例外**：`admin_audit_log` 作为管理员操作审计按合规留存（不随用户注销删除，含 `operator/action/target_id/detail`，建议按内部审计保留期另行归档清理）。
- notify/ai-query 侧：需由 runtime 同步删除（`alert_record`、`notify_send_log`、LLM 用量/对话留痕等）；在跨服务删除接口落地前，运维可按 `docs/ops/compliance-privacy.md` 的 uid 清单人工执行，或后续切换为事件驱动（outbox `USER_DELETED`）。

## 4. 数据保留与 TTL 清理

| 数据 | 位置 | 清理方式 | 默认保留 |
|---|---|---|---|
| `alert_record` | PostgreSQL | `RetentionScheduler`（biz-service，每小时第 23 分，Redis 锁 `lock:retention:alert_record`）分批物理删除 `trigger_at < now() - retention` | `72h`（`HQ_ALERT_RECORD_RETENTION_HOURS`，`HQ_RETENTION_BATCH_LIMIT=1000`，`HQ_RETENTION_MAX_BATCHES=20`） |
| `alert_record` 状态标记 | notify | notify `ExpireStale` 仍按 72h 标 `EXPIRED`（保留兼容） | 72h |
| `notify_send_log` | notify（runtime） | 现有 `CleanupSendLogsBefore` 分批删除 | 90 天 |
| `outbox_event` | outbox-publisher（runtime） | 现有清理任务 | 7 天 |
| `tick_local` | ClickHouse | 建表 TTL `+ INTERVAL 12 MONTH` | 12 个月 |
| `alert_event_detail` | Doris | `migrations/doris/V2__alert_event_detail_ttl.sql`：按天动态分区（`start=-90,end=3`）自动淘汰 | 90 天 |

- PostgreSQL 迁移：`migrations/postgres/V3__security_privacy_retention.sql` 仅新增幂等索引（`alert_record(trigger_at)`、`open_usage_log(created_at)`、`user(role)`）；`scripts/migrate/apply.sh` 按版本号/checksum 自动登记 `schema_migrations`，`verify_migrations.py` 无需改动（已验证 V1/V2/V3 在 PG 18 空库顺序执行成功且索引存在）。
- Doris 迁移需维护窗口手工执行（Doris 非分区表不能原地改动态分区）：`alert_event_detail_v2` 新表动态分区 → 回灌存量 → `RENAME` 切换 → 核验后 `DROP TABLE alert_event_detail_legacy;`；`migrations/doris` 不在 `apply.sh` 自动范围。
- 建议后续：Doris 归档表保留 90 天与下游报表/合规留存对齐；事件/告警明细如需更长保留应落对象存储冷归档。

## 5. 跨服务待办（已通过 board 上报）

- @runtime（notify）：回调/错误日志打印收件地址脱敏；`alert_record`/`notify_send_log` 按 uid 导出/删除内部接口或事件消费；每日短信/邮件默认非零额度（见 `docs/ops/anti-abuse.md` §4）。
- @runtime（ai-query）：按 uid 导出/删除留痕（如有持久化）；可信代理 XFF（`docs/ops/anti-abuse.md` §5）与 LLM 按用户日配额（`docs/ops/llm-quota-uid.md`）。

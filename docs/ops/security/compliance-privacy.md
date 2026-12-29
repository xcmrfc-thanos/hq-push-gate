# 合规与隐私：PII 脱敏、数据导出/注销与保留期治理

> 覆盖 `biz-service`、`notify`、`ai-query` 与数据库/归档层的隐私合规实现、跨服务内部端点与数据 TTL 治理。

## 1. 日志与联系方式脱敏

- **`biz-service`（`PiiMasker`）**：手机号掩码 `138****8000`、邮箱掩码 `a***@example.com`，绑定日志仅输出脱敏值。
- **`notify`（`packages/obs/privacy.go`）**：提供 `MaskEmail` / `MaskPhone` / `MaskRecipient`，回调日志不再打印明文收件地址。
- **严格禁止**：任何日志或错误信息中打印完整手机号/邮箱、口令、JWT、AK/SK、`app_secret` 或 Webhook 密钥。
- **结构化日志**：全栈 JSON 日志规范见 [loki.md](../observability/loki.md)。

## 2. 账号数据导出（`GET /api/v1/me/export`）

- 鉴权：`Authorization: Bearer <access token>`；仅返回当前 `uid` 自身数据，不包含 `password_hash`、Webhook `secret`、`app_secret` 或带 token 的 webhook URL。
- 涵盖 `biz-service` 业务表（`user`、`alert_rule`、`watch_group*`、`user_vip`、`user_webhook_endpoint`、`api_developer_config`、`open_usage_log`、`strategy_radar`、`radar_trigger_log`、`admin_audit_log`）并聚合 `notify` 内部导出接口。

## 3. 账号注销（`DELETE /api/v1/me/account`，兼容 `POST /api/v1/me/account/delete`）

- 事务内按依赖顺序清理业务数据（`open_usage_log`、`outbox_event`、`radar_trigger_log`、`strategy_radar`、`alert_rule`、`watch_group_item`、`watch_group`、`user_webhook_endpoint`、`api_developer_config`、`user_vip`、`"user"`）。
- `afterCommit` 吊销身份：删除 Redis `refresh:{uid}`、写入 `auth:deleted:{uid}` 墓碑（TTL=2h）并清除 `user_vip:{uid}` 缓存。
- 跨服务持久重试：通过 Outbox `USER_DATA_DELETE` 事件由 `outbox-publisher` 投递至 `notify` 清理 `notify_send_log` 与 `alert_record`（支持重试与死信）。
- 保留例外：`admin_audit_log` 作为管理员操作审计按合规要求留存。
- 可用性开关：`HQ_PRIVACY_NOTIFY_REQUIRED` 在 `prod` 默认为 `true`（避免半删除）。

## 4. `notify` 内部用户数据契约（`X-Internal-Token` 鉴权）

实现：`services/notify/internal/transport/user_data.go`。

- `GET /internal/v1/users/:user_id/export`：返回 `{user_id, notify_send_logs, alert_records}`（各表最多 5000 行，倒序）。
- `DELETE /internal/v1/users/:user_id/data`：事务内幂等删除 `notify_send_log` 与 `alert_record` 中该用户记录，返回 `{deleted: {notify_send_log, alert_record}}`。

## 5. `ai-query` 隐私范围确认

`ai-query` 不持久化 `uid` 关联的用户画像或联系方式：
- `fewshot_sample` 为匿名解析语料（无 `user_id`）；
- Redis 缓存键 `aicond:v2:{hash}`（30min TTL）无用户身份；
- 配额键 `llm:quota:{global|ip|user}:...` 为纯计数，CST 午夜自动过期。

## 6. 数据保留期与 TTL 策略

| 数据 | 位置 | 清理方式 | 默认保留 |
|---|---|---|---|
| `alert_record` | PostgreSQL `18` | `biz-service` `RetentionScheduler` 定时分批清理 + `notify` `ExpireStale` 与终态行（`ACKED`/`EXPIRED`）清理 | `72h` |
| `notify_send_log` | PostgreSQL `18` | `notify` 定时分批清理（`NOTIFY_SEND_LOG_RETENTION`） | `90 天` |
| `outbox_event`（`PUBLISHED`） | PostgreSQL `18` | `outbox-publisher` 定时清理（`OUTBOX_PUB_RETENTION`） | `7 天` |
| `tick_local` | ClickHouse `26.8` | 建表 `TTL + INTERVAL 12 MONTH` | `12 个月` |
| `alert_event_detail` | Doris | `migrations/doris/0001_alert_event_detail.sql` 按天动态分区（`start=-90`）自动淘汰 | `90 天` |

辅助维护 SQL：[docs/ops/sql/alert_record_cleanup.sql](../sql/alert_record_cleanup.sql)、[docs/ops/sql/doris_alert_event_detail_ttl.sql](../sql/doris_alert_event_detail_ttl.sql)。

## 7. `app_secret` 密文保护

`notify` 读取 `api_developer_config.app_secret` 采用 **fail-closed**：非空且不含 `v1:` 密文前缀直接拒绝（`secretx.ErrSecret`），解密后仅用于 HMAC 签名，绝不落日志或暴露于 API 响应。历史明文回填见 [secrets-rotation.md](secrets-rotation.md)。

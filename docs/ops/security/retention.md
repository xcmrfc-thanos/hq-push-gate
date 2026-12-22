# 隐私与数据保留期（notify / Doris 归档 / 密钥明文收口）

对应 `docs/13` §四「合规与隐私」缺口：回调日志收件地址脱敏、`alert_record` 终态清理、Doris 归档表 TTL、`app_secret` 明文暴露收口。

## 1. notify 日志收件地址脱敏

- 公共工具：`packages/obs/privacy.go`（`MaskEmail` / `MaskPhone` / `MaskRecipient`），单测 `privacy_test.go`。
- 服务商回调日志（`services/notify/internal/transport/hooks.go`）不再打印明文邮箱：`email=a***@example.com`；错误日志仅记录事件类型/用户 ID/规则数。
- 其他 notify 日志原本仅记录 `user_id`/`event_id`/渠道名，不含手机号/邮箱明文；`notify_send_log.recipient` 为数据库字段（回执对账用，非日志），按 90d 保留期清理。

## 2. `alert_record` 终态清理（notify 运行时任务）

- 配置（`NOTIFY_ALERT_RECORD_RETENTION`，默认 `72h`，与 72h 补拉保留窗口一致）：
  - `ExpireStale` 仍按 72h 扫描把超窗 `PENDING/SENT` 置 `EXPIRED`；
  - 清理任务按 `CLEANUP_INTERVAL`（默认 1h）分批删除 `status IN ('ACKED','EXPIRED') AND trigger_at < now-retention` 的终态行，单批 `CLEANUP_BATCH`（默认 1000），指标 `notify_alert_record_cleanup_total`；
  - 仅删终态，不会误删仍在补拉窗口内的 `PENDING/SENT`。
- 手工兜底/索引建议见 `docs/ops/sql/alert_record_cleanup.sql`（部分索引 `idx_alert_record_cleanup` 归 biz-security 迁移评审；当前 72h 清理会走 `trigger_at` 条件，数据量大时建议加索引）。

## 3. Doris 归档表 TTL

- `migrations/doris/V1__alert_event_detail.sql` 的 `alert_event_detail` 未定义分区/保留期；清理 SQL 见 `docs/ops/sql/doris_alert_event_detail_ttl.sql`：
  - 默认按日删除 `trigger_at < now - 90 天` 的归档明细（保留期可按合规口径调整）；
  - 当前表无时间分区，采用条件 `DELETE`；若后续迁移改为按 `trigger_at` 天级动态分区，可改为 `DROP PARTITION` / `dynamic_partition.start`（迁移归 biz-security）。
- 仍需调度平台/运维侧把该 SQL 挂到每日定时任务（CronJob/调度平台），runtime 不直接建外部调度。

## 4. `app_secret` 明文暴露收口

- runtime 侧（notify `PGStore.DeveloperByUser`）已 **fail-closed**：`api_developer_config.app_secret` 非空且不带 `v1:` 密文前缀时返回 `secretx.ErrSecret`，不再接受/使用 legacy 明文，也不再解密后暴露到响应；解密后仅用于 Webhook HMAC 签名，不落日志。
- `secretx.MaskSecret` 继续用于管理接口配置脱敏展示；`channel/webhook.go` 错误信息不包含 `AppSecret`。
- **需 biz-security 协同**（不在 runtime 文件范围）：在 notify 切流前用同一 `HQ_MASTER_KEYS` 将 `api_developer_config.app_secret` 存量明文回填为 `v1:<kid>:...` 密文；核对 SQL 见 `docs/ops/sql/alert_record_cleanup.sql` 末尾注释。未回填用户的开发者 Webhook 在 notify 侧会拒绝（不影响邮件/短信/IM 与 WS 主链路）。

## 5. 其他保留期

- `notify_send_log`：`NOTIFY_SEND_LOG_RETENTION=90d`（已有清理任务，指标 `notify_send_log_cleanup_total`）；
- `outbox_event` PUBLISHED：`OUTBOX_PUB_RETENTION=7d`（已有清理任务，指标 `outbox_cleanup_deleted_total`）。

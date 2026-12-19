# 用户数据导出/注销清理（notify / ai-query 范围确认）

对应 `docs/13` §四「无账号注销与数据导出」跨服务分工：biz-service 账号导出/注销接口聚合业务表；notify 提供内部端点清理/导出通知侧数据；ai-query 确认无 uid 关联持久 PII。

## 1. notify 内部端点（X-Internal-Token 鉴权，biz-service 调用）

- `GET /internal/v1/users/:user_id/export`
  - 返回 `{user_id, notify_send_logs:[...], alert_records:[...]}`（各表最多 5000 行，按时间倒序；内部令牌鉴权）。
  - 字段含渠道发送记录（渠道/收件地址/状态/错误/时间）与告警投递记录（delivery/event/rule/symbol/时间/状态）。
- `DELETE /internal/v1/users/:user_id/data`
  - 事务内删除 `notify_send_log`、`alert_record` 中该 `user_id` 的行，返回 `{deleted:{notify_send_log:N, alert_record:M}}`（幂等）。
  - 不触碰 `api_developer_config` / `user_vip` / `"user"`（归 biz-service 管理与事务处理）。

实现：`services/notify/internal/transport/user_data.go`、`services/notify/internal/repository/pg_store.go`（ExportUserData / DeleteUserData），单测 `user_data_test.go`。跨 worker 接线：biz-security 在 `/api/v1/me/export` 与账号注销流程中按需调用这两个内部端点（同一 `INTERNAL_TOKEN`）。

## 2. notify 防滥用默认额度

`services/notify/internal/config/config.go` 将默认日额度从 0（不限）调整为安全非零值（均可通过环境变量覆盖，`<=0` 才表示不限）：

| 环境变量 | 默认 |
|---|---|
| `NOTIFY_MAIL_DAILY_LIMIT` | `5000` |
| `NOTIFY_MAIL_USER_DAILY_LIMIT` | `50` |
| `NOTIFY_SMS_DAILY_LIMIT` | `500` |
| `NOTIFY_SMS_USER_DAILY_LIMIT` | `20` |

## 3. ai-query 范围确认

- 不存储 uid 关联的用户画像/联系方式；持久化数据仅：
  - `fewshot_sample`（匿名解析语料：question/condition_json/status，无 user_id；由内部管理标注，不按用户关联）；
  - Redis 缓存键 `aicond:v2:{hash}`（30min TTL，无 user_id）、LLM 日配额键 `llm:quota:{global|ip|user}:...`（至 CST 午夜 TTL，仅计数）与 LLM 渠道配置（管理侧）。
- 因此账号导出/注销在 ai-query 侧无需按 uid 删除记录；用户输入仅在请求内存/日志流中处理，日志为 JSON 结构化且不落盘用户身份（trace_id 随机）。如未来增加用户级对话历史，再补充对应内部导出/删除端点。

# 商业化与通知渠道设计（通知渠道层 / 商业化层 / 开放平台层）

> 状态：`v1.0.0` 设计与规范（实施分期见 §10）；冻结契约（[03-data-and-contracts.md](../architecture/03-data-and-contracts.md) §1/§2 proto/Topic/告警 ID 语义）零变更，
> 本设计全部落在"加表、加字段、加适配器、加鉴权模式"，不触碰冻结项。
> 业务规则来源：产品运营设计（套餐配额/渠道偏好/降级/熔断/开放平台），本文负责映射到 hq-push-gate 架构。

---

## 1. 定位与三层分解

| 层 | 内容 | 依赖 | 实施状态 |
|---|---|---|---|
| **L1 通知渠道层** | 邮件（SMTP / 阿里云 DirectMail）/短信适配器、服务商回调、退订闭环、渠道偏好降级、成本熔断 | notify 状态机 + Redis 熔断键位（[03-data-and-contracts.md](../architecture/03-data-and-contracts.md) §5） | 第一期（已落地） |
| **L2 商业化层** | 套餐（free/vip1~3）、H5/API 配额、短信权限门控 | biz-service + `user_vip` 表 + `alert_rule` | 第二期（已落地） |
| **L3 开放平台层** | AK/SK 签名鉴权、WebHook 投递（v2 签名/重试）、开发者 WS（60s ticket）、事件报文 | ws-gateway + notify webhook 通道 + `api_developer_config` | 第三期（已落地） |

**核心判断**：核心告警链路（Flink 规则匹配 → alert_event → ws_push → 补拉）已实现且强于外部方案
（对方"WS 断线不补发靠客户兜底"，本系统为 Kafka 持久化 + 72h 补拉，商业化时这是分级服务能力）。
本设计不重建链路，只在其上加"渠道"与"商业"两层。

---

## 2. 与现有架构的映射（复用清单）

| 本设计概念 | 落到现有架构 | 说明 |
|---|---|---|
| "行情扫描触发告警投 MQ" | Flink TickRuleJob → alert_event（已有） | 不动（Kafka 流总线，无 RocketMQ） |
| "订阅表 user_stock_subscribe" | **不建新表**：`alert_rule` 就是其超集（PRICE_ABOVE/BELOW/PCT_CHANGE + condition JSON + symbol + cooldown） | 配额 = `count(alert_rule where user_id and status=1)`；条件 JSON 内加 `direction` 字段表达"只涨报/只跌报"（RuleMsg.condition 是 string 装 JSON，**不改 proto，无需 ADR**） |
| "WS 推送告警给开发者" | 复用 ws-gateway（64 槽位/订阅/心跳/drain 全现成），**60s 一次性 ticket 鉴权**（[05-security-and-api.md](../architecture/05-security-and-api.md) §5.2，禁 `?accessKey=` 防 AK 进日志） | 与用户 JWT 并列（tk_ 票据或 JWT） |
| "MQ 消费做渠道决策" | notify 消费 alert_event（已有）→ **新增投递决策器**（渠道偏好/熔断/降级）→ 通道适配器 | notify 状态机/重试/死信全部复用 |
| "history 补偿接口" | `GET /alerts?cursor=`（已有，72h 窗口） | 开发者文档直接引用 |
| "防抖冷却" | alert_rule.cooldown_sec（已有，Flink 内实现） | 默认 60s，套餐可上调 |
| "全局限流键" | [03-data-and-contracts.md](../architecture/03-data-and-contracts.md) §5 预留的 `rl:{scope}:{id}` | 熔断计数直接用此键位 |
| 用户体系 | user 表（已有）+ user_vip（新增，1:1 扩展） | 不改 user 表结构 |

---

## 3. 套餐与配额（L2）

### 3.1 套餐档位（产品口径，硬编码于业务层，DB 可覆盖）

| 用户类型 | H5 页面订阅上限 | 开放 API 订阅上限 | 短信权限 | 渠道偏好 |
|---|---|---|---|---|
| 免费 free | 5 | 20 | ❌ 不可用 | 仅邮件 |
| vip1 | 10 | 50 | ✅ | 可选 优先短信/优先邮件 |
| vip2 | 20 | 100 | ✅ | 可选 |
| vip3 | 50 | 300 | ✅ | 可选 |

- 配额单位 = **生效的 alert_rule 数**，**双闸校验（方案 b，2026-09-11 定稿）**：
  - **入口闸**：`count(source=h5) ≤ h5_max_sub`、`count(source=api) ≤ api_max_sub`——两入口互不侵蚀（H5 用满 5 不占 API 额度，反之亦然）；
  - **总量闸**：`count(全部活跃) ≤ h5_max_sub + api_max_sub`——混合使用总量有界（free 25 / vip1 60 / vip2 120 / vip3 350）；
  - 废弃原"合并统计对单入口上限"口径：混合使用时有效上限=max(两档)，会使低档入口（H5 的 5 只）形同虚设；
  - 原"防两入口叠加绕过"诉求由入口闸天然保证：任一入口都无法超过自身档位。
- 前端仅展示，**校验只在 biz-service 后端**（两入口统一经 APISIX → biz-service，架构天然防绕过）；
- 免费用户 API 给 20 只 > H5 的 5 只：面向开发者的获客设计，但**短信权限一律关闭**，保护短信成本。

### 3.2 配额校验流程（POST /rules 与 POST /api/v1/alarm/subscribe 共用）

```text
1. 鉴权（JWT / accessKey）→ 解析 user_id
2. 读 user_vip（Redis 缓存 user_vip:{id}，TTL 5min；未命中回源 PostgreSQL）
3. 分组计数：count(alert_rule where user_id=? and status=1 group by source)（h5 / api 两桶）+ 总数
4. 双闸校验（任一不过 → 400 "超出当前套餐最大订阅数量"）：
   入口闸：source 计数 + 本次新增(1~2 条) <= 对应档位（h5→h5_max_sub / api→api_max_sub）
   总量闸：总数 + 本次新增 <= h5_max_sub + api_max_sub
5. 免费 user + channel_prefer=sms → 400 拒绝
6. 校验 stock_code/symbol 合法性（symbol_meta 存在性）
7. 写入 alert_rule（source=h5|api）→ outbox → rule_bcast 热更新（既有链路）
```

> 代码对齐注记：现实现为合并计数对单入口上限（原口径），双闸改造属小改
> （RuleService/SubscribeService 计数 SQL 加 group by source + 一次总数查询），随下一代码批次落地。

### 3.3 订阅模型映射（关键设计：subscribe 是 alert_rule 的糖衣）

`POST /api/v1/alarm/subscribe` 入参（产品口径）：

```json
{
  "stockCode": "600000",
  "riseThreshold": 0.05,
  "fallThreshold": -0.05,
  "channelPrefer": "sms | email"
}
```

内部映射（**不扩展 RuleType 枚举，无 ADR**）：

| 入参 | 生成 alert_rule |
|---|---|
| riseThreshold>0 且 fallThreshold<0 | 一条 `PCT_CHANGE`，condition=`{"threshold":0.05,"direction":"both"}`（涨跌幅绝对值，既有语义） |
| 仅 rise>0 | 一条 `PCT_CHANGE`，condition=`{"threshold":0.05,"direction":"up"}` |
| 仅 fall<0 | 一条 `PCT_CHANGE`，condition=`{"threshold":0.05,"direction":"down"}` |
| 绝对价格（可选扩展） | `PRICE_ABOVE`/`PRICE_BELOW`，threshold=价格 |

- `direction` 为 condition JSON 内新增键，Flink RuleMatchFunction 解析适配（纯代码，不动 proto）；
- `channelPrefer` 落 alert_rule 新列（见 §8），空则继承 user_vip.channel_default；
- 订阅删除 = alert_rule status=0（停用），DELETE /api/v1/alarm/subscribe?subscribeKey= 按订阅标识停用（代码 SubscribeController 退订按 subscribeKey，非 stockCode）。

### 3.4 行情权益矩阵（v1.0，ADR-040 落地）

WS 行情通道按 `user_vip.plan_type` 门控与差频（quote 合并帧 per-conn，丢旧保新天然支持长间隔）：

| 用户类型 | quote 合并帧间隔 | kline 周期档位 |
|---|---|---|
| free | **10s**（降频） | 仅 `kline@1m` |
| vip1~vip3 | **3s**（quote@3s 默认契约） | `kline@1m/3m/5m/15m/30m/60m/1d` 全周期 |

- **数据源**：Redis `user_vip:{id}`（值 `planType|expireEpochSec`，TTL 5min；expire 已过按 free）。biz-service 写路径同步（grant / 到期降级 / planOf 回填），ws-gateway 只读 Redis 免打库（ADR-040）；
- **sub 门控**：free 订阅 `kline@3m+` 的 channel 被忽略（权益白名单）；vip 全开放；`quote@3s` 是默认行为，free 实际按 10s 合并帧下发；
- **复核**：ws-gateway 每 `ENTITLE_RECHECK`（默认 5min）按在线 user_id 复核，降级/封号后存量连接**下一复核周期内**降档（差频 10s）并摘除越权 kline 周期（ADR-040 语义）；
- **亚分钟口径**：3s/10s 仅实时流，不落 CK（与 ADR-041 一致）。

---

## 4. 通知渠道层（L1）

### 4.1 投递决策器（notify 消费 alert_event 后新增的步骤）

```text
alert_event → 查 user_vip + alert_rule.channel_prefer → 决策：

【优先短信】
  allow_sms=1 且 全局短信日额度未熔断 且 用户短信日额度未满 且 服务商健康（定义见 §4.3）
    → 短信 + 邮件（邮件为同步备份留存，永远发）
  任一不满足 → 仅邮件（自动降级）

【优先邮件】
  仅邮件；
  振幅达重大阈值（后台配置，如 |pct| >= 9.8%）
    → 尝试补发短信（仍受熔断限制，且仅当 allow_sms=1——free 用户一律不补发）
```

要点：**"优先短信"≠100% 短信**；邮件永远是兜底通道，保证告警不丢。

### 4.2 通道适配器（notify 内新增 infrastructure 适配器，接口统一）

```go
type Channel interface {
    Send(ctx context.Context, msg OutboundMessage) (providerMsgID string, err error)
}
// 实现：mailAdapter（阿里云 DirectMail HTTP API）、smsAdapter（短信服务商）、
//      webhookAdapter（开发者回调，L3）
```

- 每次投递写 `notify_send_log`（§8）：user_id、rule_id、channel、provider_msg_id、状态、错误；
- 失败走 notify 既有重试（notify_retry）与死信（dead_letter）链路，零新机制。

### 4.3 成本熔断与单用户限额（Redis，rl: 键位）

| 键 | 语义 | 到达后行为 |
|---|---|---|
| `rl:mail:daily:{yyyyMMdd}` | 邮件全局日发送量（INCR+当日过期） | 停止邮件，告警日志（已短信熔断时：**告警事件仅落 inbox 等补拉**） |
| `rl:sms:daily:{yyyyMMdd}` | 短信全局日发送量 | **关闭短信通道，全部用户降级邮件**（server_notice 广播给开发者） |
| `rl:sms:user:{uid}:daily:{yyyyMMdd}` | 单用户短信日上限 | 该用户降级邮件 |
| `rl:mail:user:{uid}:daily:{yyyyMMdd}` | 单用户邮件日上限 | 该用户静默（inbox 仍可补拉） |

阈值来自 env（NOTIFY_MAIL_DAILY_LIMIT 等），运营后台可调（本期 env，后台界面后续批次）。

**服务商健康判定（§4.1 决策树的"服务商健康"输入，2026-09-11 补定义）**：
以 `notify_send_log` 为事实源——某 channel 近 5 分钟发送 ≥10 条且失败率 >50% → 该 channel
熔断 300s（Redis 共享态，复用 LLM 网关 circuit 模式），熔断期间该渠道请求按上表降级，
冷却到期自动恢复探测。

**IM / 开发者 WebHook 降级矩阵（补全）**：

| 通道 | 失败行为 |
|---|---|
| dd / feishu 群机器人 | notify_retry 链路内重试耗尽 → 降级邮件 + send_log 记 DEGRADED（仅该用户 channel_default=dd/feishu 时生效） |
| 开发者 webhook（L3） | 不参与日额熔断；失败走 notify_retry → dead_letter（出站 HMAC/防重放见 §6.3），由开发者侧对账 |

### 4.4 退订闭环

邮件模板自带退订链接（DirectMail 捕获）→ EventBridge 回调（§5）→
`dm:Feedback:Unsubscribe` → 该 user 全部 alert_rule `status=0`（停用，可恢复）→
生成 `user_unsubscribe` 事件推送开发者（L3）→ 投递侧即时的 inbox 记录保留（供审计）。

---

## 5. 服务商回调（服务商 → 本系统，HTTP WebHook）

### 5.1 入口

| 回调 | 路径（APISIX 公网 HTTPS，免 JWT 但带签名校验） | 处理 |
|---|---|---|
| EventBridge 邮件事件 | `POST /internal/hooks/dmail`（APISIX 路由单独放行+IP 白名单） | 验签 → 同步落 notify_send_log（回执量级低，**不进 MQ，无需新 Topic/ADR**；>100/s 再评估新 Topic 届时走 ADR） |
| 短信回执 | `POST /internal/hooks/sms` | 验签 → 落库 |

原则：hook 入口只做**验签 + 参数校验 + 落库**，重业务（退订展开等）异步 goroutine；
200 快速返回，服务商重试策略不冲突。

> **崩溃窗口与兜底（2026-09-11 补）**：200 之后进程崩溃会丢失该条事件的处理——普通投递回执
> 可接受（下一条事件自愈）；**退订类事件（dm:Feedback:Unsubscribe、短信回执退订）必须同步幂等
> 落库后再 200**（单行 INSERT 代价可接受），否则"用户已退订仍继续发信"属合规敏感故障。
> 兜底依赖服务商侧重试：EventBridge 投递失败按退避至少重试 3 次（服务商控制台可配），
> 接入验收时须确认该配置已开启。

### 5.2 关键事件

```json
{"source":"dm.aliyuncs.com","type":"dm:Deliver:Succeed","data":{...}}   // 投递成功
{"type":"dm:Deliver:Fail"}                                              // 退信/失败
{"type":"dm:Feedback:Unsubscribe"}                                      // 邮件退订（删全部订阅）
```

---

## 6. 开放平台（L3，面向 API 开发者）

### 6.1 接入模型

- 开发者在 user 体系注册 → 分配 `access_key` + `app_secret`（api_developer_config）；
- 订阅/查询 REST：**AK/SK 签名鉴权**（`/open/v1/*`，[05-security-and-api.md](../architecture/05-security-and-api.md) §5——`X-Signature=HMAC-SHA256(...)` + timestamp ±300s + nonce 防重放；**不使用裸 `Bearer accessKey`**）；
- 事件推送二选一：**WS 长连接**（复用 ws-gateway，**60s 一次性 ticket**，禁止 `?accessKey=` 直连防 AK 进日志，[05-security-and-api.md](../architecture/05-security-and-api.md) §5.2）或 **WebHook**（notify webhookAdapter，v2 签名）。

### 6.2 开发者 WS（复用 ws-gateway）

- 地址 `wss://<domain>/ws?ticket=<60s 一次性票据>`：先经 `/open/v1/ws-ticket`（AK/SK 签名）换票，
  ws-gateway TicketAuth 取票后换 user_id 并即焚（v1.0 已实装；原设计的裸 accessKey 分支弃用）；
- 推送链路**完全复用**：alert_event → notify 决策 → 路由 ws_push 槽位 → SlotConsumer → hub 下发；
- 事件 JSON（服务端输出层组装，不改 proto；AlertEvent.detail_json 携带扩展字段）：

```json
{"eventType":"alarm_event","eventId":"...","userId":"api_user_001","source":"api",
 "subscribeId":123,"stockCode":"600000","price":10.23,"changeRate":0.062,
 "alarmType":"rise","threshold":0.05,"triggerTime":"...","channel":"sms+email",
 "smsSendOk":true,"emailSendOk":true}
```

另有 `subscribe_changed`（可选开）、`user_unsubscribe`（必推）、`server_notice`（熔断广播）。

### 6.3 WebHook 投递（webhookAdapter）

- POST hook_url，头：`X-Hook-Sign: sha256=HMAC(app_secret, ts.nonce.SHA256(body))`（**v2 防重放**，[05-security-and-api.md](../architecture/05-security-and-api.md) §5.3）、`X-Hook-Timestamp`、`X-Hook-Nonce`、`X-Hook-Version: 2`、`X-Event-Type`、`X-Request-Id`；
- 2xx 成功；非 2xx 重试 3 次（2s/5s/10s，复用 notify_retry）；耗尽落库供查询，**不阻塞主流程**；
- 断线/失败不补推，开发者用 `GET /alerts?cursor=` 补偿（已有接口，文档引用）。

---

## 7. 接口契约（新增/调整，均走 APISIX 边缘）

| 接口 | 说明 | 鉴权 |
|---|---|---|
| `POST /api/v1/alarm/subscribe` | 创建订阅（糖衣，映射 `alert_rule`，§3.3） | JWT（AK/SK 面在 `/open/v1`，[05-security-and-api.md](../architecture/05-security-and-api.md) §1.1） |
| `DELETE /api/v1/alarm/subscribe` | 按 subscribeKey 停用订阅（SubscribeController `@RequestParam subscribeKey`） | 同上 |
| `GET /api/v1/alarm/subscriptions` | 订阅列表（= 生效 `alert_rule` 投影） | 同上 |
| `GET /api/v1/alarm/history` | 未单独建别名路由；客户端统一使用 `GET /api/v1/alerts?cursor=` 补拉与分页查询 | JWT |
| `GET /api/v1/developer/config` / `PUT` | 开发者 `push_mode`/`hook_url` 配置（开放面 `GET /open/v1/developer/config` 使用 AK/SK） | JWT |
| `POST /internal/hooks/dmail`、`/internal/hooks/sms` | 服务商回调（APISIX 单独路由+限流） | 验签 |

冻结项核对：不新增/删除 Topic、不改 proto 字段、告警 ID 语义不变；新增 REST 路径与表均不属冻结范围。

---

## 8. 数据模型变更（迁移实况与草案）

> **历史存档说明（ADR-043/044/051）**：本节 §8.1~§8.3 的 SQL 代码块是**早期关系型库迁移草案历史存档**，
> 其中的 `BIGINT` / `AUTO_INCREMENT` / `DATETIME` 主键与类型描述已过时；现行权威 DDL 已统一收敛至 `migrations/postgres/0001_init.sql`，
> 全部业务主键与引用列均已统一为 `UUID DEFAULT uuidv7()`（标准带横线字符串）。

### 8.1 V3（已合并至 `migrations/postgres/0001_init.sql`，原 V3 商业化与渠道表）

```sql
-- 用户套餐（与 user 1:1；plan_type: free/vip1/vip2/vip3）
CREATE TABLE user_vip (
  user_id          BIGINT PRIMARY KEY,
  plan_type        VARCHAR(16) NOT NULL DEFAULT 'free',
  expire_time      DATETIME NULL,
  h5_max_sub       INT NOT NULL DEFAULT 5,
  api_max_sub      INT NOT NULL DEFAULT 20,
  allow_sms        TINYINT NOT NULL DEFAULT 0,
  channel_default  VARCHAR(8) NOT NULL DEFAULT 'email',   -- sms|email|dd|feishu
  dingtalk_webhook VARCHAR(512) NULL,   -- 钉钉机器人绑定：URL[|加签secret][|关键词]
  feishu_webhook   VARCHAR(512) NULL,   -- 飞书机器人绑定：同上
  updated_at       DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
);

ALTER TABLE `user` ADD COLUMN email VARCHAR(254) NULL UNIQUE;  -- H5 默认邮箱/退订反查键

ALTER TABLE alert_rule
  ADD COLUMN channel_prefer VARCHAR(8) NULL COMMENT 'sms|email|dd|feishu，NULL=继承套餐',
  ADD COLUMN source         VARCHAR(8) NOT NULL DEFAULT 'h5' COMMENT 'h5|api',
  ADD COLUMN subscribe_key  VARCHAR(64) NULL,
  ADD KEY idx_source (source);

CREATE TABLE notify_send_log (
  id              BIGINT PRIMARY KEY AUTO_INCREMENT,
  user_id         BIGINT NOT NULL,
  rule_id         BIGINT NOT NULL DEFAULT 0,
  event_id        VARCHAR(64) NOT NULL DEFAULT '',
  channel         VARCHAR(8) NOT NULL,             -- mail|sms|webhook
  provider        VARCHAR(32) NOT NULL,
  recipient       VARCHAR(320) NOT NULL DEFAULT '',
  provider_msg_id VARCHAR(128) NULL,
  status          VARCHAR(16) NOT NULL,            -- SENT|FAIL|DEGRADED|UNSUBSCRIBED
  error           VARCHAR(512) NULL,
  created_at      DATETIME DEFAULT CURRENT_TIMESTAMP,
  KEY idx_user_time (user_id, created_at),
  KEY idx_event (event_id),
  KEY idx_recipient (recipient)
);

-- 自检修复：alert_record.id 采用 IDENTITY 自增（已整合至 migrations/postgres/0001_init.sql）
ALTER TABLE alert_record MODIFY id BIGINT NOT NULL AUTO_INCREMENT;
```

> 注（v1.0.0 现状）：Webhook / 飞书 / 钉钉 / 企业微信多端点已统一收口至单表 `user_webhook_endpoint`，支持按规则与策略雷达多对多绑定。

### 8.2 开放层表草案（已整合至 `migrations/postgres/0001_init.sql`）

```sql
CREATE TABLE api_developer_config (
  user_id     BIGINT PRIMARY KEY,
  access_key  VARCHAR(64) NOT NULL UNIQUE,
  app_secret  VARCHAR(128) NOT NULL,            -- 流水线注入，禁止明文提交（v1.0 起 v1: AES-GCM 密文，legacy 明文兼容）
  push_mode   VARCHAR(8) NOT NULL DEFAULT 'ws', -- ws|webhook
  hook_url    VARCHAR(512) NULL,
  push_subscribe_changed TINYINT NOT NULL DEFAULT 0
);
```

### 8.3 后续演进表摘要（已全部整合至 `migrations/postgres/0001_init.sql`）

- **`llm_provider` / `llm_model`**：LLM 多提供商渠道表，`api_key_enc` 为 `v1:` AES-256-GCM 密文（[05-security-and-api.md](../architecture/05-security-and-api.md) §7.2），`model_type=chat|embedding|image`；
- **`notify_channel`**：通知渠道密文表（mail/sms），`config_enc` 承载 SMTP/短信 AK 配置，30s TTL 热加载；
- **`open_usage_log`**：开放面计量（access_key/path/status/latency），计费数据底座；
- **`admin_audit_log`**：管理操作审计（grant 套餐/rotate secret/用户治理等）；
- **`user.phone`**：用户手机号列（短信收件人），`uk_phone` 唯一索引；
- **清理索引**：`outbox_event(status, published_at)` / `notify_send_log(created_at)`，支撑数据生命周期清理 Job（[03-data-and-contracts.md](../architecture/03-data-and-contracts.md) 保留策略章节）。
- 迁移应用统一走 `scripts/migrate/apply.sh`（`schema_migrations` 幂等 + SHA-256 checksum 校验）。

---

## 9. 安全与风险（吸收外部设计坑点 + 本架构补充）

1. 配额校验只在 biz-service 后端；H5/API 共享 `count(alert_rule)` 防两入口叠加绕过；
2. "优先短信"必须降级（§4.1），防行情集体异动打爆短信账单；免费用户短信权限硬关闭；
3. WebHook/回调必须验签（HMAC）；开发者 app_secret 流水线注入，仓库零凭据；
4. 回调入口 APISIX 单独路由 + 来源 IP 白名单，与业务 API 隔离；
5. 邮件文案强制风险提示、自带退订；短信带 TD 退订（合规）；
6. WS 离线消息语义：开发者 WS 不补发（付费开发者可用 /alerts 补拉窗口分级——本系统已有能力，作增值卖点）；
7. 邮件/短信服务商凭据仅 env/密钥服务；仓库与示例零凭据字面量。

---

## 10. 实施分期

| 阶段 | 内容 | 验收口径 |
|---|---|---|
| **第一期（渠道层，已落地）** | SMTP / DirectMail 适配器 + EventBridge 回调 + 退订闭环 + 熔断 + `notify_send_log` + SMS/IM/webhook 接线 | 邮件/IM/短信告警端到端送达；退订停用订阅；熔断降级可观测 |
| **第二期（商业层，已落地）** | `user_vip` + 配额校验 + 短信权限门控 + 渠道偏好降级 + `PCT_CHANGE` `direction` 支持 | 免费/付费档位配额拦截正确；优先短信降级路径实测 |
| **第三期（开放层，已落地）** | AK/SK 签名 + 开发者 WS（60s ticket）+ WebHook v2 签名投递 + 事件报文 | 开发者从订阅到收到 WS/WebHook 告警端到端；签名校验拒绝伪造 |

---

## 11. 订阅规则类型体系（选股/告警规则全量设计）

> 设计原则：
> 1. **proto RuleType 冻结枚举（5 个）不扩展**——所有新类型映射到既有枚举 + condition JSON 参数化；
>    `INDICATOR` 枚举本就预留，时序/指标类全部落入它，无需 ADR（condition 是 string 装 JSON）。
> 2. 每个类型 = `condition JSON schema` + 触发语义 + 数据依赖 + Flink 匹配要点 + 防抖建议。
> 3. 分三批落地：T0=现有 tick 流即可；T1=需日线宽表；T2=需指标算子/新数据源。

### 11.0 通用 condition 公共字段（所有类型可叠加）

| 字段 | 类型 | 说明 |
|---|---|---|
| `direction` | up/down/both | 涨跌方向过滤（PCT_CHANGE 用；up=只报涨） |
| `once` | bool | 触发一次后自动停用（目标价提醒场景；权威撤销 = bcast DELETE，不用 Flink 状态，见 §11.8） |
| `session` | open/close/all | 生效时段（默认 open=仅盘中） |
| `expire_at` | int64 | 订阅有效期（毫秒），过期 Flink 侧丢弃 |

> Flink 实现注意：`once` 需要 keyBy(symbol+rule) 后的 keyed 状态做"已触发"标记（MapState，TTL=当日）。

> 规范形口径（ADR-042，v1.0 起强制）：`threshold` 一律为**正幅值**，方向由 `direction` 表达
> （负值输入由解析/校验层归一化为 `direction:"down"`）；查询侧边界语义与 Flink 触发语义对齐
> （up: pct≥t / down: pct≤-t / both: \|pct\|≥t）；`limit:true` 时 direction 仅允许 up/down。

### 11.1 T0 批：tick 实时可算（已落地）

| # | 类型（用户语义） | 枚举映射 | condition schema | 触发语义 | 防抖 |
|---|---|---|---|---|---|
| 1 | 价格涨至/突破 | PRICE_ABOVE | `{"threshold":12.5}` | 最新价 > 阈值 | cooldown 已有 |
| 2 | 价格跌至/跌破 | PRICE_BELOW | `{"threshold":9.8}` | 最新价 < 阈值 | 同上 |
| 3 | 进入价格区间 | PRICE_RANGE | `{"low":10,"high":12}` | 落入 [low,high] | 同上 |
| 4 | 涨幅达 X%（相对昨收） | PCT_CHANGE | `{"threshold":5,"direction":"up"}` | pct≥X 且涨 | 同上 |
| 5 | 跌幅达 X% | PCT_CHANGE | `{"threshold":5,"direction":"down"}` | pct≥X 且跌 | 同上 |
| 6 | 双向波动超 X% | PCT_CHANGE | `{"threshold":5,"direction":"both"}`（现行为） | \|pct\|≥X | 同上 |
| 7 | **快速拉升** | PCT_CHANGE | `{"threshold":2,"window_sec":60}` | 窗口内价格变化≥X%（脉冲检测） | 窗口天然防抖 |
| 8 | **快速跳水** | PCT_CHANGE | `{"threshold":2,"window_sec":60,"direction":"down"}` | 同上反向 | 同上 |
| 9 | **涨停预警** | PCT_CHANGE | `{"threshold":9.8,"direction":"up","limit":true}` | 接近/触及涨停（板块涨跌幅按代码段：主板10/创业板科创板20/北交所30/ST 5） | 只报首次 |
| 10 | **跌停预警** | PCT_CHANGE | `{"threshold":9.8,"limit":true,"direction":"down"}` | 同上反向 | 只报首次 |
| 11 | 成交量突破 | INDICATOR | `{"indicator":"VOLUME","op":">","value":1e6}` | 累计量 > 阈值 | cooldown |

实现要点：
- #7/#8 需 Flink keyBy 后的窗口状态：`MapState<slot, refPrice>`（窗口起点价），对比当前价；窗口滚动用 process 定时器或滑动 `window_sec` 聚合。
- #9/#10 涨停价 = pre_close × (1+板块幅度)，四舍五入到 0.01；`limit:true` 时 threshold 由 Flink 推导，用户只给 direction。
- 全部基于 tick 双字段（last/pre_close），无外部依赖。

### 11.2 T1 批：日线/分钟线宽表后（依赖 `stock_daily` / `stock_daily_indicator` 宽表）

> 已收口至 `scripts/daily/compute_daily_indicators.py`（收盘聚合与日频指标宽表计算）与 `services/ai-query`（20 类参数化条件）。

| # | 类型 | 枚举映射 | condition schema | 触发语义 |
|---|---|---|---|---|
| 12 | 放量（量比） | INDICATOR | `{"indicator":"VOL_RATIO","op":">","value":2}` | 实时量/过去5日均量 > X |
| 13 | 缩量至地量 | INDICATOR | `{"indicator":"VOL_RATIO","op":"<","value":0.3}` | 同上反向 |
| 14 | 创 N 日新高 | INDICATOR | `{"indicator":"NEW_HIGH","period":20}` | 现价 > 近 N 日最高收盘 |
| 15 | 创 N 日新低 | INDICATOR | `{"indicator":"NEW_LOW","period":20}` | 对称 |
| 16 | 站上均线 | INDICATOR | `{"indicator":"MA","period":20,"op":"cross_up"}` | 上穿 MA20 |
| 17 | 跌破均线 | INDICATOR | `{"indicator":"MA","period":20,"op":"cross_down"}` | 下穿 MA20 |
| 18 | 均线金叉/死叉 | INDICATOR | `{"indicator":"MA_CROSS","fast":5,"slow":20,"op":"golden\|dead"}` | 快线上穿/下穿慢线 |
| 19 | 连涨 N 天 | INDICATOR | `{"indicator":"CONSEC_UP","days":3}` | 日收盘连续上涨 |
| 20 | 连跌 N 天 | INDICATOR | `{"indicator":"CONSEC_DOWN","days":3}` | 对称 |
| 21 | 布林带触轨 | INDICATOR | `{"indicator":"BOLL","period":20,"band":"upper\|lower"}` | 触及上/下轨 |
| 22 | RSI 超买/超卖 | INDICATOR | `{"indicator":"RSI","period":14,"op":">","value":70}` | 标准公式 |
| 23 | MACD 金叉/死叉 | INDICATOR | `{"indicator":"MACD","op":"golden\|dead"}` | DIF 上穿/下穿 DEA |

实现要点：
- 指标基线（均量/MA/前高）**收盘后由离线任务预计算**写入 CK `stock_daily` 宽表 + 热值推 Redis（`ind:{market}:{symbol}:{indicator}`），Flink 触发时读基线对比——Flink 不自算长窗口历史。
- "上穿/金叉"需要前值状态：Flink ValueState 存上一 tick 与基线的关系，状态翻转时触发（天然一次）。

### 11.3 T2 批：基本面/事件类（远期，需数据源立项）

| # | 类型 | 数据源 | 示例 |
|---|---|---|---|
| 24 | PE/PB 阈值 | 财报日频宽表 | "PE<20" |
| 25 | 市值区间 | 同上 | "市值 50~100 亿" |
| 26 | 板块异动 | 板块指数聚合 | "板块涨幅前 10" |
| 27 | 龙虎榜/大宗 | 交易所披露 | 事件型推送 |
| 28 | 公告关键词 | 公告源 NLP | "业绩预告预增" |

### 11.4 通知策略字段（与 condition 平行，规则级，不进 proto）

| 字段 | 落点 | 说明 |
|---|---|---|
| `cooldown_sec` | alert_rule（已有） | 同规则防抖 |
| `once` | condition 公共字段 | 触发即停 |
| `channel_prefer` | alert_rule（已有，V3） | 订阅级渠道偏好 |
| `quiet_hours` | alert_rule 扩列（后续） | 静默时段（如 22:00-08:00 只进 inbox 不推） |
| `digest` | alert_rule 扩列（后续） | 汇总模式：收盘后 15:30 一封汇总（邮件/IM），替代实时逐条 |

### 11.5 订阅糖衣 API 映射（/api/v1/alarm/subscribe 扩展）

| 用户表达 | 请求示例 | 生成规则 |
|---|---|---|
| "跌破 9.8 提醒我" | `{"type":"price_below","price":9.8}` | #2 |
| "涨到 15 提醒我" | `{"type":"price_above","price":15,"once":true}` | #1 + once |
| "涨超 5% 通知" | `{"type":"pct_change","pct":5,"direction":"up"}` | #4 |
| "60 秒拉了 2 个点" | `{"type":"spike","pct":2,"window_sec":60}` | #7 |
| "快涨停了叫我" | `{"type":"limit_up"}` | #9 |
| "放量了说一声" | `{"type":"volume_ratio","ratio":2}` | #12 |
| "连涨 3 天" | `{"type":"consec_up","days":3}` | #19 |

订阅级 `channelPrefer` 校验规则：免费用户仅允许 email（§3.1）；vip 允许 sms/dd/feishu/email；
`channel_prefer` 只接受白名单值，非法值 400。

> 实现现状（审计注记）：本表 `type` 映射为**设计稿**；现实现 subscribe 糖衣仅接
> `stockCode / riseThreshold / fallThreshold / channelPrefer`（SubscribeController），
> type/once/spike 等扩展随 T0 收尾与 T1 演进补齐。

### 11.6 分期与工作量

| 批次 | 类型 | 依赖 | 说明 |
|---|---|---|---|
| T0（已落地） | #1-#11（11 种） | 无（现有 tick 流） | 实时计算引擎匹配（`go` / `flink`）+ `direction`/`limit`/`once` + 滑窗状态 |
| T1（已落地于查询侧） | #12-#23（12 种） | `stock_daily` + `stock_daily_indicator` 宽表 | 由 `scripts/daily/compute_daily_indicators.py` 与 `services/ai-query` 承载 |
| T2（远期规划） | #24-#28 | 基本面/事件数据源立项 | 单独立项评估 |

### 11.7 双引擎评估架构（设计决策）

28 种规则按数据节奏拆成**两个评估引擎**，避免实时路径扛不动日频语义：

| 引擎 | 规则 | 数据 | 触发 |
|---|---|---|---|
| **实时引擎**（`market-worker` `go` 引擎 / Flink `TickRuleJob`） | T0 批 11 种（tick 双字段可算） | `tick_raw` 流 | 逐 tick |
| **日频引擎**（收盘批量评估作业） | T1 批 12 种（MA/量比/新高/连涨等） | `stock_daily` 宽表 + `INDICATOR` 规则表 | 每交易日收盘后一次 |

决策理由：
1. T1 的基线（均量/MA/前高）需要历史窗口——实时路径逐 tick 读 Redis 基线在 10 万 tick/s 下不可行；
2. 日频规则的语义本来就是"收盘确认"，批量评估零状态、可重放、实现成本远低于流式路径；
3. 批量评估直接产出冻结契约的 `alert_event` 进 Kafka，渠道层（notify）/WS 通知全链路复用，零改动。

落点：日频指标与评分作业已落位于 `scripts/daily/`，生产环境通过 `deploy/k8s/30-jobs/` CronJob 定时调度。

**`stock_daily` 宽表**（CK）：`ReplacingMergeTree(ingest_version) ORDER BY (market, symbol, date)`，
列：date、OHLC、pre_close、pct_chg、volume、amount、amplitude、vol_ma5、vol_ratio、high_20d、low_20d、consec_up_days、consec_down_days。
来源：kline_local 1m 收盘聚合 + 东财日线对账修正；派生列（量比/连涨天数）由日批任务回填。

### 11.8 once 自动停用闭环（复用退订机制）

`once:true` 的规则触发后必须自动停用（目标价场景）。方案：**notify 消费 alert_event 后检查
condition.once → 停用规则（status=0）→ 向 rule_bcast 发 DELETE（复用退订已建机制）**。
> 设计注记（2026-09-08 成文）：退订/once 停用的 rule_bcast DELETE 由 notify 直发（RuleBcastPublisher，
> hooks.go 既有实现，退订闭环依赖）——属补偿性副作用（幂等 DELETE、低频），不经过 outbox_event
> （outbox 保业务写入原子性；撤销事件由停用动作触发，直发不破坏一致性）。
- 不用 Flink 状态做 once：作业重启丢状态会重复触发；bcast DELETE 才是权威撤销；
- 触发到 DELETE 传播之间的重复告警由 cooldown_sec（默认 60s）吸收，可接受；
- 用户重新激活 = 重建规则（新 version），既有链路无感。

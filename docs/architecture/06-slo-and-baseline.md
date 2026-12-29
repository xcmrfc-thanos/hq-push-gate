# 设计基线与验收口径

> 项目：hq-push-gate 智析平台 | 版本：V2.1 冻结基线（含 2026-09-07 FC 修订，与 09 V2.3 对齐）
>
> 本文档是 `docs/architecture/` 架构基线的统一约束。若其他文档与本文冲突，以本文为准；冻结项变更必须新增 ADR。
>
> **修订记录（2026-09-07，文档集自检 FC 决策，经变更控制流程）**：
> 1. **FC-1 阶段 Flink 拓扑**：§4.2 表 阶段 行"Flink 1 JM+2 TM"修订为 **"Flink 2 JM HA + 2~4 TM"**（与 技术选型基线 V2.3 一致；checkpoint/savepoint 语义不变，ADR-028 仍有效）。
> 2. **FC-2 阶段 PostgreSQL 高可用**：§4.2 "阶段 主从或托管高可用"修订为 **"阶段 单实例 + 每日备份（scripts/backup/backup.sh），阶段 起主从"**——3 台虚机预算装不下主从；RPO/RTO 以 ADR-027 为目标，阶段 主从后达标（OLTP 已按 ADR-043 切换为 PostgreSQL 18）。
> 3. **FC-3 变更控制口径**：明确——**冻结项（协议/Topic/JWT 边界/验收线/技术栈）变更必新增 ADR；新增数据库表、新端点、新增适配器按 版本演进记录 §2.6 登记即可，不强制 ADR**。v1.0~v1.0 已补录 ADR-032~040（docs/architecture/07-adr.md）。
> 4. **交付基线**：~~v1.0~v1.0 在 `feature/llm-gateway` 分支，合入主干 后本文档引用即生效~~ **已于 2026-09-08 全量合入主干（v1.0~v1.0），本文全部引用即时生效**（2026-09-11 更新）。

## 1. 冻结目标

本项目验证多源行情接入、流式计算、条件预警和实时推送在高可用、高性能、高并发场景下的工程可行性。主链路固定为：

```text
行情源 -> hq-gateway(+RUM) -> Kafka -> 计算引擎(go: market-worker | flink: Flink 2.3.1) -> alert_event -> notify(内嵌 alert-inbox + Outbox 中继) -> ws-gateway -> 客户端(ACK)
行情源 -> hq-gateway -> Kafka -> market-worker(push) -> ws-gateway -> 客户端
行情源 -> Kafka -> market-worker(ingest) -> ClickHouse
alert_event -> market-worker(ingest) -> ClickHouse alert_event_detail (90 天 TTL 归档)
```

AI 筛选、补数、公式沙箱和非 WebSocket 渠道均不进入实时预警主链路。

## 2. 架构冻结项

| 领域 | 冻结决策 |
|---|---|
| 边缘入口 | APISIX 终止公网 TLS，负责路由、边缘限流和基础 JWT 校验 |
| WebSocket | ws-gateway 负责 WS 握手复核、业务授权、连接和投递；默认走 APISIX HTTP/2 或 HTTP Upgrade 代理，不采用未定义的 L4 透传鉴权混合模式 |
| 实时计算 | 可插拔引擎 `MARKET_WORKER_COMPUTE_MODE=go|flink`（Compose/`dev-desktop` 默认 `go` 内置于 `market-worker`，`staging`/`prod` 默认 `flink` 运行 Flink `2.3.1`），不直接写 ClickHouse |
| 行情扇出与入库 | `market-worker` 统一消费 `tick_raw`/`snapshot_kline`/`alert_event`，分别承担 200ms 合并扇出与 ClickHouse 批量入库（含 90d `alert_event_detail` 归档，独立开关可拆角色部署） |
| 告警投递与 Outbox | `notify` 内嵌 `alert-inbox` 模块与 Outbox 中继（`FOR UPDATE SKIP LOCKED`，`USER_DATA_DELETE` 进程内处理），负责 `alert_event` 投递状态机、用户展开、重试和死信 |
| 推送 Topic | 使用固定 64 分区的 `ws_push` Topic，通过 `gateway_slot` 路由；实例持有槽位租约并手动消费对应分区，禁止按实例动态创建 Topic |
| 规则同步 | RuleMsg 只广播规则，不携带 user_ids；用户订阅由业务库和 Redis 索引维护 |
| 时序存储 | ClickHouse 保存 tick/K 线/日频指标/评分宽表与 90 天 `alert_event_detail` 归档；PostgreSQL 18 保存业务事务；Redis 8 保存热状态；无常驻 Doris（未来 BI 可经 External Catalogs 外部挂载） |
| 扩展能力 | 通过 market 元数据增加市场，不修改公共消息结构和上层业务接口 |

## 3. 环境与资源口径

| 环境 | 资源 | 可验收内容 | 不承诺内容 |
|---|---|---|---|
| dev | 单机 Docker Compose | 功能闭环、接口契约、规则热更新、基础推送 | HA、百万连接、生产级吞吐 |
| benchmark-small | 10~15 台 8C16G 虚机 | 10 万 tick/s、10 万连接、100 万规则状态、核心故障恢复 | 100 万连接实测、百亿行冷查询 |
| benchmark-large | 最低 8 个专用 8C16G WS 节点 + 2 个 8C16G 压力源节点，数据平面独立部署 | 100 万 WS 连接、分级推送、重连风暴和连接层资源曲线 | 完整 OLAP 集群同时满载的端到端承诺 |

100 万连接是连接层的可水平扩展目标，不是 `benchmark-small` 的实测线。基准测试与交付报告必须分别标注“实测值”“设计目标”和“外推值”。

## 4. 用户规模演进阶段

用户规模只作为运营分档，节点扩容以峰值在线连接、tick 速率、告警速率和存储增长达到任一阈值为准。以下“在线连接”指峰值 WS 长连接数，“节点”指可独立扩容的计算/存储实例，不包含托管控制面。用户区间采用左闭右开，临界值归入后一阶段；`S1~S6` 保留给性能和混沌实验编号。

| 阶段 | 注册用户 | 峰值在线连接 | 推荐部署 | 主要目标 | 升级触发 |
|---|---:|---:|---|---|---|
| 阶段 启动期 | 0~1,000 | 0~100 | Compose 或 1~2 台虚机；PostgreSQL 18/Redis 8/ClickHouse 单副本；`MARKET_WORKER_COMPUTE_MODE=go` | 功能闭环、接口契约、行情落库、数据备份、基础监控 | 在线连接持续超过 100、单机 CPU/内存超过 70%、出现明显消息积压 |
| 阶段 内测期 | 1,000~5,000 | 100~300 | 3 台左右；APISIX 1、业务 2、WS 2；**PostgreSQL 单实例 + 每日备份（FC-2 修订）**；ClickHouse 单节点；Kafka/CK/Redis 可缩容混部；`go` 模式运行 | 稳定运行、基础重启恢复、WS 重连和告警补拉 | 在线连接超过 300、tick 超过 3 万/s、Redis 内存超过 60% |
| 阶段 小规模生产期 | 5,000~10,000 | 300~1,000 | 4~6 台；Kafka 3 broker、Flink 2 JM HA + 2~4 TM（`flink` 模式，FC-1 修订）、WS 2~3、Redis 主从、PostgreSQL 主从、ClickHouse 基础副本 | 基础 HA、限流、滚动发布、告警服务端不丢 | 在线连接超过 1,000、峰值告警超过 500/s、任一核心组件持续反压 |
| 阶段 增长期 | 10,000~100,000 | 1,000~10,000 | benchmark-small 规格；实时、推送、查询资源池隔离；WS 按连接数扩容 | 10 万 tick/s、10 万连接基线、故障演练、可观测性 | 在线连接超过 10,000、Kafka lag 持续增长、WS 单实例超过 15 万或出口超过 60% |
| U4 大规模期 | 100,000~1,000,000 | 10,000~100,000 | 独立 K8s 资源池；WS/Redis/压力源独立扩展；存储分片和归档 | 多 AZ、重连风暴、分级推送、水平扩展线性度 | 在线连接超过 100,000、单集群出口超过 70%、Redis 分片热点或规则状态恢复超时 |
| U5 超大规模验证期 | 1,000,000+ | 100,000+ | benchmark-large；6 个工作 WS 实例+2 个冗余实例起步，按槽位扩容 | 百万连接、连接层容量曲线、2 小时长稳和混沌验证 | 由实测结果和新增 ADR 决定，不按用户数自动扩展架构 |

### 4.1 阶段通用原则

1. 全阶段 可以减少副本、分区和节点，但不改变公共消息字段、Topic 名称、告警幂等、ACK/cursor 和服务职责。
2. 全阶段 不要求完整 HA；必须保留备份、健康检查、日志、指标和一键恢复流程。
3. 阶段 开始启用核心组件故障演练；阶段 才进入 benchmark-small 的正式吞吐和连接验收。
4. U4~U5 的扩容优先作用于 ws-gateway、Redis、Kafka 分区和出口带宽，不把连接压力转嫁给 PostgreSQL 或 ClickHouse。
5. 任何阶段若告警可靠性、数据一致性或安全边界不满足，不得通过增加节点掩盖问题，必须先修复对应链路。

### 4.2 PostgreSQL 18 扩展策略（ADR-043）

PostgreSQL 初期不做水平分库分表。用户、规则、策略雷达、分组和告警投递状态的访问规模通常低于行情、WS 和 Kafka 链路，优先采用以下顺序：

```text
单主单库 -> 主从/高可用 -> 读写分离 -> 告警表按时间分区与归档 -> 垂直拆分 -> 水平分库分表
```

具体规则：

1. 阶段：单 PostgreSQL 18 实例，使用索引、备份和版本化迁移（SHA-256 校验）；不启用 Debezium。
2. 阶段：单实例 + 每日备份（scripts/backup/backup.sh），阶段 起主从（FC-2 修订）；仍不分库分表。
3. 全阶段：`alert_record` 按 `trigger_at` 做月度或季度分区，并将超过 72 小时的投递状态归档；规则和用户表继续保持单库，便于事务和规则版本管理。
4. U4 以后：先按职责垂直拆分用户/规则库和告警投递库；只有单表数据量、写入 QPS、锁竞争或备份恢复时间达到阈值时，才新增 ADR 设计水平分片。

水平分片不得以 `user_id` 之外的随机键作为默认方案。若未来确需分片，用户和规则按 `user_id` 路由，告警投递按 `user_id` 与时间归档组合路由，并通过应用层生成全局 `delivery_id`；不能依赖跨分片自增主键、跨库 JOIN 或分布式事务。

## 5. WebSocket 与路由协议

### 5.1 连接状态

- ws-gateway 本地保存连接对象、订阅详情和发送队列。
- Redis 保存 `conn:{userId}` 到 `gateway_id` 的映射、订阅摘要和 TTL 心跳。
- 单实例按 20 万连接规划，`6 个工作实例 + 2 个故障冗余实例`作为百万连接目标拓扑。
- 行情消息允许丢旧保新；告警消息使用独立高优先级队列，不得被行情队列挤掉。

### 5.2 固定推送 Topic

> ws_push payload 含 QuoteBatch/AlertDelivery/**Kline**（proto oneof 既有；v1.0 起 Kline 闭合 bar 进入实时流，推 OneMsg 语义不变）。

`ws_push` 固定为 64 个逻辑槽位，分区键为 `gateway_slot`，消息同时携带 `gateway_id`。Redis 保存 `gateway_slot -> gateway_id` 的带版本租约；`market-worker` 和 `notify` 依据租约写入目标分区，`ws-gateway` 手动消费自己持有的分区。扩缩容只调整槽位租约和 drain 状态，不创建或删除 Topic；槽位数量不足时先扩充固定 Topic 的预留分区并通过 ADR 变更。

### 5.3 鉴权边界

公网 TLS 在 APISIX 终止，APISIX 执行边缘 JWT 校验；ws-gateway 在 Upgrade 阶段再次校验短期 access token 或 reconnect ticket，并执行用户、市场和标的授权。任何一层失败都关闭连接。reconnect ticket 只能用于短期重连，不替代业务授权。

## 6. 告警可靠性与补拉

### 6.1 标识与状态

- `event_id`：一次规则命中的全局事件，唯一键为 `rule_id + rule_version + trigger_window`。
- `delivery_id`：一次事件面向一个用户的投递，唯一键为 `event_id + user_id`。
- **alert-inbox 实现为 notify 内嵌模块**（不独立成服务、不独立消费组）：notify 消费 alert_event 后先幂等落库（PENDING，批量写、速率=事件速率，受 notify 消费速率整形），再推送并推进状态，写库失败进入 notify_retry 绝不丢。
- notify、ws-gateway 和客户端均按 `delivery_id` 幂等。
- **保留窗口 = 72 小时**（与 Kafka `alert_event` 3d 保留对齐）：alert_record 按日滚动清理；超窗未 ACK 的投递标记 EXPIRED；明细由 `market-worker` 归档 ClickHouse `alert_event_detail`（90 天 TTL），归档后仅支持离线查询、不支持在线补投。

### 6.2 投递流程

```text
Flink -> Kafka alert_event -> notify: alert-inbox 幂等落库(PENDING) -> 推送 ws_push -> client ACK(-> SENT/ACKED)
                                                      |-> notify_retry -> dead_letter
客户端重连 -> GET /alerts?cursor=... -> 返回未 ACK 且未过期的投递 -> 客户端去重并 ACK
```

服务端保证 Kafka 和 alert-inbox 保留窗口（72 小时）内不丢事件；客户端保证在该窗口内可通过 cursor 补拉。超过保留窗口的事件仅保留在 ClickHouse `alert_event_detail`（90 天 TTL）供审计查询，不承诺在线补投。验收指标：

- 服务端事件丢失数 = 0；
- 保留窗口内可补拉投递数 = 100%；
- 重复投递可被 `delivery_id` 去重；
- 死信必须可观测、可重放、可审计。

## 7. 规则广播与订阅

RuleMsg 固定包含：`rule_id、version、op、market、symbol、rule_type、condition、cooldown_sec`。不得携带 `user_ids`。

Flink 只判断规则命中；notify 根据 PostgreSQL 规则关系和 Redis 热订阅索引展开用户投递。规则版本按规则单调递增，Flink 丢弃旧版本；Debezium 只做周期对账和重发，不作为第二条实时下发通道。

## 8. 存储幂等

ClickHouse tick 和 K 线表必须包含 `event_id` 或等价的 `source_seq`，并设置 ReplacingMergeTree 版本列。`market-worker` 以 Kafka 批次和源事件键记录写入结果；重复消费不得产生业务重复记录。实时查询不得依赖 `FINAL` 才能满足核心延迟目标，去重策略必须在写入和查询模型中显式定义。

## 9. 最终验收线

| 类别 | benchmark-small | benchmark-large |
|---|---|---|
| tick 稳定吞吐 | 100,000/s，持续 30 分钟 | 100,000/s，持续 30 分钟 |
| 价格规则端到端延迟 | P99 < 2s | P99 < 2s |
| WS 连接 | 100,000，稳定 30 分钟 | 1,000,000，稳定 2 小时 |
| 活跃规则 | 1,000,000，版本对账一致 | 1,000,000，版本对账一致 |
| 故障恢复 | 单组件 MTTR < 5 分钟 | ws 实例故障后保留窗口（72h）内 100% 可补拉 |
| 告警可靠性 | 服务端丢失 0，保留窗口内可补拉 100% | 同左 |
| 查询 | Redis 命中 P99 < 10ms；冷查询单独记录 | 同左，独立记录资源曲线 |

## 10. 变更控制

以下内容属于冻结项：核心 Topic、公共消息字段、告警 ID 语义、补拉 cursor、存储职责、TLS/JWT 边界、环境验收线和技术栈。后续只有在实测数据证明当前方案不满足验收线时，才允许通过新增 ADR 变更，并同步更新本文件及受影响文档。

**冻结项 → 权威出处指针（2026-09-11 补，补齐仲裁域）**：

| 冻结领域 | 权威出处 |
|---|---|
| 运行时版本基线（全栈统一 Java 21 LTS、Spring Boot 4.1.4、Flink 2.3.1、Go 1.27.4、Python 3.13） | [03-架构决策记录-ADR.md](./07-adr.md)（ADR-048 取代 ADR-031） |
| 行情通道权益门控与差频（free 10s / vip 3s、kline 周期白名单） | ADR-040/041 + docs/product/02-plans-and-channels.md §3.4 |
| 宿主机端口段（23001+） | README「端口规划」节 |
| 错误码与报文信封 | docs/architecture/05-security-and-api.md §2/§3 |
| U 阶段定义与升级阈值 | 本文 §4（本文即权威） |

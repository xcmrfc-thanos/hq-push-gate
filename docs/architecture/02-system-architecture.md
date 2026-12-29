# 总体架构设计

> 项目：hq-push-gate 智析平台 | 版本：v1.0.0（2026-12 精简拓扑与可插拔计算引擎版，基于 ADR-043~053） | 关注点：高可用（HA）、高性能（HP）、高并发（HC）
>
> 环境、协议和验收统一口径见 [06-slo-and-baseline.md](./06-slo-and-baseline.md)。

## 1. 架构总览

```
                         【客户端层（web/）】
      PC Web (React 19+AntD)    H5 (React 19+AntD Mobile)    Admin 运维台
              │  HTTPS / WSS / RUM          │  HTTPS / WSS / RUM
              └──────────────┬──────────────┘
                             ▼
        【接入层】 CDN/OSS(静态) + LB(DNS轮询/LVS)
                             │
                     APISIX 3.21 网关集群 (×2+)
        TLS / JWT(typ=access) / 共享限流 / 可信 X-User-Id / WSS分流
        ┌────────────┬───────┴────────┬─────────────────┐
        ▼            ▼                ▼                 ▼
【业务服务层】   【推送服务层】      【AI服务层】         【数据接入层】
 biz-service    ws-gateway(Go:23024) ai-query(Py3.13)     hq-gateway(Go:23021)
 (SpringBoot    notify(Go:23023)     NL2DSL+LLM网关       东财实时/sim模拟源
  4.1.4+Java21  (alert-inbox 72h     3MB快照+统一评分     协议清洗/Protobuf
  规则/雷达/    内置 Outbox 中继     /api/v1/scores/*     POST /api/v1/rum
  商业化/隐私)  多端点Hooks/重试)    三层配额+吊销校验    (SLRU+TTL 限流)
        │            │                 │                    │
        │ Outbox     │ 消费/生产        │ 宽表查询           │ tick_raw
        ▼            ▼                 │                    ▼
【消息总线】 Apache Kafka 4.4 KRaft 集群 (RF=3)
   tick_raw | rule_bcast(compact) | alert_event | snapshot_kline | ws_push | notify_retry | dead_letter
        │                                                        ▲
        ▼                                                        │
【实时计算与入库层】 market-worker (Go:23022)  ⇄  Apache Flink 2.3.1 (可选)
   MARKET_WORKER_COMPUTE_MODE=go|flink (共享 proto/fixtures/conditions/{valid,invalid}_rule.json)
   go 模式：market-worker 内置轻量规则与 1m K 线引擎（Compose / dev-desktop 默认）
   flink 模式：Flink 2.3.1 KeyedCoProcess / RocksDB / ProtoTypeSerializer（staging / prod 默认）
   同步承担：200ms 合并刷 Redis 快照 + 64 槽 ws_push 扇出 + ClickHouse 批量入库（含 90d alert_event_detail）
        │
        ▼
【存储层】 ClickHouse 26.8 LTS (tick_local / kline_local / stock_snapshot_latest / stock_daily_indicator / stock_daily_score / 90d alert_event_detail)
          PostgreSQL 18 (0001_init OLTP / Outbox / SecretBox 加密凭据)
          Redis 8.2 (热快照 / 订阅索引 / 槽位租约 fencing / 批量冷却 / LLM 配额 / JWT 吊销)
        │
        ▼
【可观测层】 OTel Collector 0.167 + Tempo 3.1 + Prometheus 3.13 + Loki 3.7 + Alloy 1.23 + Grafana 13.4 + Chaos Mesh
```

## 2. 组件职责表

| 组件 | 技术栈 | 职责 | 扩展方式 |
|---|---|---|---|
| hq-gateway | Go 1.27.4 | 对接行情源 WS/模拟源；`FailoverSource`（含 `SessionAware` 非交易时段休眠感知）多源容灾；`kafkax` 1ms `BatchTimeout` 批量发布 `tick_raw`；内置 **`POST /api/v1/rum`**（SLRU+TTL 按 IP 限流、`rum_*` 指标） | 按市场/数据源水平加实例 |
| Kafka | 3 broker | 流总线：削峰、解耦、重放 | 加 broker/分区 |
| market-worker | Go 1.27.4 | `:23022`，合并行情扇出（微批 `KlinePipeline` + 200ms 合并刷 Redis 快照 + 64 槽位 `ws_push`）、ClickHouse 批量落库（`tick_local`/`kline_local`/90d `alert_event_detail` + `DeadLetterWithErr` 失败不提交 offset）与**可插拔实时计算引擎**（`MARKET_WORKER_COMPUTE_MODE=go|flink`） | 加实例（role 开关可拆分部署） |
| Flink Job（可选） | Java 21 + Flink 2.3.1 | 仅在 `MARKET_WORKER_COMPUTE_MODE=flink`（`staging`/`prod` 默认）启用；1m 防乱序 K 线聚合、`KeyedCoProcessFunction` 分片规则匹配（`ProtoTypeSerializer` + `withIdleness`） | 加 TaskManager |
| ws-gateway | Go 1.27.4 | `:23024`，64 分片 `userConns`/`activeConns` Hub；轮转 `SubIndex.Touch` 续期；一次性 `ws-ticket`；权益差频与无锁 Redis RPC；槽位租约 fencing；优雅排空停机 | 加实例，客户端重连再平衡 |
| notify | Go 1.27.4 | `:23023`，消费 `alert_event`；**内嵌 `alert-inbox` 72h 投递状态机**；**内置 Outbox 中继**（`FOR UPDATE SKIP LOCKED` 认领发布 `rule_bcast`，`USER_DATA_DELETE` 进程内处理）；有界 `DigestManager`；`SecretBox` 解密多端点凭据；多渠道异步投递 | 加实例 |
| biz-service | Java 21 + Spring Boot 4.1.4 | 用户/鉴权/Turnstile/RBAC、规则批量启停（`batchUpdateStatus`）、`KlineService` 直查 `stock_daily`、策略雷达（`FOR UPDATE SKIP LOCKED` + JDK 21 虚拟线程 + 5s 去重缓存）、共享 `HttpClient`、Hikari 池 20；Outbox | 加 Pod |
| ai-query | Python 3.13 + FastAPI | **~3 MB 进程内全市场快照**（2s Redis 热刷 + 5m/事件 PG/CK 温刷）、L0 `fast_parser.py`、`/ai/chat` 缓存、15m 频次预览缓存、异步 `FewshotRepo` 飞轮、并发 `/readyz`、`ClickHouseCircuit` `BaseException` 修复、**统一四维评分接口**（`GET /api/v1/scores/{market}/{symbol}?days=30`、`POST /api/v1/scores/batch`） | 加 Pod |
| APISIX | APISIX 3.21 | 唯一公网入口：TLS、JWT(`typ=access`)、Redis 共享限流、可信 `X-User-Id` 注入、WSS 透传、403 阻断公网 `/api/v1/admin/*` | 加节点 |
| 存储与可观测 | PG 18 / CK 26.8 / Redis 8.2 / Kafka 4.4 / OTel 0.167 + Tempo 3.1 + Loki 3.7 + Grafana 13.4 | 见 §6 存储设计与 ADR-047/048/052/053 | 见 ADR-043 / ADR-048 / ADR-052 |

## 3. 核心数据流

### 3.1 实时行情与预警主链路（优先级0）

```
行情源/模拟源 ──▶ hq-gateway(解析/清洗/标准化, 5ms)
  ──▶ Kafka tick_raw (10ms)
  ├─▶ 实时计算层（MARKET_WORKER_COMPUTE_MODE=go|flink）:
  │     go 模式：market-worker 内置 Go 引擎 / flink 模式：Flink 2.3.1 (50~300ms)
  │     ├─ 命中(过冷却检查) ──▶ Kafka alert_event (10ms)
  │     └─ K线闭合 ──▶ Kafka snapshot_kline ──▶ market-worker 扇出 ──▶ ws_push（Kline payload）
  ├─▶ market-worker 推送流水线: 最新价内存聚合, 合并窗口默认 200ms（可调）
  │     ├─ 刷 Redis 热快照
  │     └─ 扇出固定 ws_push（gateway_slot 路由） ──▶ ws-gateway ──▶ 客户端
  └─▶ market-worker 入库流水线 ──▶ ClickHouse (tick_local/kline_local/90d alert_event_detail, 异步)
alert_event ──▶ notify: alert-inbox 幂等落库(PENDING) ──▶ 推送 ws_push ──▶ 客户端 ACK
             └─▶ 落库/推送失败 ──▶ notify_retry ──▶ 死信(监控)
```

延迟预算（P99）：解析 5ms + Kafka 2×10ms + 实时计算 300ms + alert-inbox/notify 30ms + ws_push 10ms + 下行 10ms ≈ **< 400ms**（价格类规则），全链路目标 < 2s 留足余量。

### 3.2 规则热更新（可插拔计算引擎 + Log Compaction）

```
用户提交规则 ──▶ APISIX ──▶ biz-service (RuleService / SubscribeService)
  ├─ PostgreSQL 持久化（alert_rule + endpoint_ids_json）+ outbox_event（同一事务）
  └─ notify 内置 Outbox 中继 (FOR UPDATE SKIP LOCKED) ──▶ Kafka rule_bcast（cleanup.policy=compact）
计算引擎（共享 proto/fixtures/conditions/{valid,invalid}_rule.json 夹具）：
  ├─ go 模式：market-worker 引擎消费 rule_bcast 热更新内存规则表（可选 PG 冷启动水合）
  └─ flink 模式：Flink TickRuleJob KeyedCoProcessFunction (ProtoTypeSerializer + withIdleness)
```

### 3.3 查询链路（Redis 热快照 + ClickHouse 宽表直查）

```
K线/行情查询 ──▶ biz-service (QuoteService / KlineService)
  1. Redis 管道热快照 snap:{market}:{symbol}（按索引回填 symbol）──命中──▶ 返回 (P99<10ms)
  2. ClickHouse 26.8 分区裁剪直查（kline_local，全参数绑定）──▶ 返回 (P99<200ms)
标的模糊检索 ──▶ PostgreSQL symbol_meta（转义 LIKE，LIMIT 20）
历史告警 ──▶ PostgreSQL alert_record 分页 / ClickHouse alert_event_detail（90 天归档）
```

### 3.4 AI 智能选股与策略雷达旁路推送链路（双核闭环）

```
多轮自然语言 ──▶ APISIX (JWT + 可信 X-User-Id) ──▶ ai-query (Python 3.13 FastAPI)
  ├─ Redis 校验 revoke:access:{jti} / auth:deleted:{uid} + 三层原子配额
  ├─ L0 fast_parser.py 确定性快路径 → 未命中走 LLM 熔断网关（多渠道加权 + 异步 Few-shot 飞轮 + /ai/chat 缓存）
  ├─ ~3 MB 进程内全市场快照（StockRow 原子替换：2s Redis snap:* 热刷 + 5m/POST /internal/v1/ai/cache/refresh 温刷）
  │   └─ 融合 PG symbol_meta/symbol_score_latest + CK stock_daily_indicator + Redis 实时行情（回源兜底全参数绑定 CK）
  └─ 确定性盘面客观汇总（附免责声明）──▶ 返回 PC/H5 工作台（单票 Flink 订阅 OR 保存为策略雷达）

全市场策略雷达 ──▶ biz-service (RadarScheduler: FOR UPDATE SKIP LOCKED + JDK 21 虚拟线程 + 5s 去重缓存)
  ├─ 按扫描间隔调 ai-query /api/v1/ai/screen 计算入池/离池差集（radar_enter / radar_exit）
  ├─ Redis 批量管道冷却（仅派发成功后写入冷却）
  └─ 调 notify 多端点 Hooks（HMAC v2 Webhook / 飞书 / 钉钉 / 企微 / 邮件 / 短信）+ 触发日志落库

日频四维评分 ──▶ CronJob compute_daily_scores.py (18:00 Asia/Shanghai, 纯统计零 LLM)
  └─ 写 CK stock_daily_score (3y) + PG symbol_score_latest → POST /internal/v1/ai/cache/refresh 即时预热快照
```

## 4. 高可用（HA）设计

### 4.1 组件级 HA 策略

| 组件 | HA 机制 | 故障切换时间 |
|---|---|---|
| APISIX | 多节点 + LB/DNS；无状态 | 秒级 |
| 业务服务/notify/market-worker | K8s 多副本 + PDB + 反亲和 + 探针自愈 | < 30s |
| hq-gateway | 多实例按**数据源分片**（每实例独占 source/分区集，天然不重不漏——现行方式）；"分区 leader 选举主备热备"为目标态未实现（规划态演进项） | < 10s |
| ws-gateway | 多实例；实例故障客户端自动重连其他实例（LB 分流），重连后 REST 补拉 | 1~3s（客户端侧） |
| Kafka | RF=3，min.insync.replicas=2，acks=all | broker 切换 < 10s |
| Flink | HA（K8s JobManager 高可用）+ 增量 checkpoint 30s + RocksDB | TM 故障自动恢复 < 2min；JM 故障 < 1min |
| PostgreSQL 18 | CloudNativePG 一主二从流复制 + 自动故障切换 | < 60s |
| Redis | K8s `RedisReplication` + `RedisSentinel`（默认）；百万连接场景扩展为 3 主 3 从 Cluster | < 10s |
| ClickHouse | ReplicatedMergeTree 双副本（含 90d `alert_event_detail`） | 自动同步 |

### 4.2 故障场景矩阵（混沌演练清单）

| 注入故障 | 影响 | 系统行为 | 验证目标 |
|---|---|---|---|
| kill Kafka 单 broker | tick 部分区不可写 | 生产者重试 + 分区 leader 重选举 | 不丢数，恢复 < 30s |
| kill Flink TM | 预警计算中断 | checkpoint 恢复重启，规则状态还原 | 告警不丢（at-least-once），MTTR < 2min |
| kill PostgreSQL 主 | 规则写入失败 | CloudNativePG 自动提升从库；服务连接池重连 | 规则变更延迟 < 1min |
| kill ws-gateway 实例（≈15w 连接） | 大规模重连 | 其余实例恒速准入（5w/s）+ 客户端抖动退避 + TLS 复用；Redis 路由更新 | 保留窗口内投递可补拉，重连风暴不打崩集群 |
| ws-gateway 全组滚动发布 | 分批断连 | maxUnavailable: 0 + drain 通知逐实例摘除；HPA 先扩后缩 | 用户无感（应用层自动重连） |
| kill ClickHouse 节点 | 历史查询部分失败 | 副本接管；market-worker 批量写入重试 | 查询可用，写入不丢 |
| 行情源断流 | 无新 tick | hq-gateway 切备用源/模拟源；断流告警 | 切换 < 10s |
| ClickHouse 过载 | AI/历史筛选慢 | 熔断 + 排队限流；不影响预警链路 | 链路隔离验证 |

### 4.3 降级与熔断策略

1. **链路优先级**：实时预警 > 行情推送 > 查询 > AI 筛选 > 统计分析；
2. 行情推送可降级：拉大合并窗口 500ms→2s、只推自选标的；**预警推送不可降级**；
3. 查询降级：ClickHouse 慢时 `ai-query` 回落 3 MB 进程内快照 / Redis 旧快照（附 stale 标记）；
4. AI 服务熔断（`ClickHouseCircuit` / LLM 网关熔断），熔断期间返回缓存结果；
5. 推送洪峰：ws_push topic 堆积超过水位 → 丢弃旧行情快照只推最新（快照类可丢）；alert 类不可丢，走重试。

### 4.4 数据可靠性

1. tick 链路 at-least-once：Kafka acks=all；market-worker 写 CK 失败重投，CK 唯一键去重（ReplacingMergeTree）；
2. 告警链路 at-least-once + 端到端幂等：alert_event 使用 event_id，面向用户投递使用 delivery_id；alert-inbox、notify、ws-gateway、客户端按 delivery_id 去重；
3. 规则变更：PostgreSQL 为 source of truth，notify 内置 Outbox 中继 `FOR UPDATE SKIP LOCKED` 至少一次发布 `rule_bcast(compact)`，必要时可配合周期对账补偿保证最终一致；
4. Kafka 保留 3 天可重放；CK 冷数据归档 S3。

## 5. 高性能（HP）设计

| 手段 | 位置 | 说明 |
|---|---|---|
| Protobuf 序列化 | 全内部链路 | tick 消息 ~40B，比 JSON 小 60%+，解析 CPU 低 |
| 批量 + 合并 | hq-gateway/notify(Outbox) `kafkax` 1ms `BatchTimeout` + 批量发布；market-worker 200ms 合并 + 微批 `KlinePipeline`；biz `batchUpdateStatus` | 摊薄网络/序列化/SQL 开销 |
| 多级缓存与内存快照 | `ai-query` ~3 MB 进程内全市场快照（2s 热 / 5m 温）+ 15m 频次预览缓存；Redis → CK | 5,300 标的筛选亚毫秒级完成，免引入 ES 等重型分析库 |
| 分区裁剪与跳数索引 | CK `tick_local`/`kline_local`/`stock_snapshot_latest` minmax skip indexes、`stock_daily` 年分区；PG `pg_trgm` GIN | 历史与模糊查询免全表扫描 |
| Flink 优化 | RocksDB 增量 checkpoint；共享 `ValueState<SpikeSlidingWindow>`；`onceFired` `MapState<String, Long>`；POJO `KlineBaselineState`；`TraceHeaders` 快路径 | 消除冗余状态与反序列化开销，吞吐 ≥ 10w tick/s |
| Go 热路径去锁与零派生 | `packages/resilience` `DoSync`/`DoValueSync`（无额外 goroutine）、无锁 Redis RPC、64 分片 `userConns`/`activeConns`、轮转 `SubIndex.Touch`、有界 `DigestManager` | 消除高并发锁争用与调度抖动 |
| Java 并发与池化 | `RadarScheduler` `FOR UPDATE SKIP LOCKED` + JDK 21 虚拟线程 + 5s 去重缓存；共享 `HttpClient`；Hikari 连接池 20；`KlineService` 直查 `stock_daily` | 多副本无锁调度，避免线程/连接风暴 |
| 前端渲染与分包 | `web` rAF 批处理 `upsertQuotes`、单例 `QuoteSocket`（`channels`/`onKline`）、逐行 `useQuote` 记忆化、Admin 7 个懒加载 Tab（首包 `957 kB → 112 kB`） | 消除高频 tick 渲染风暴与大首屏包 |
| 连接层 | Go goroutine + gorilla/websocket（epoll 由 net poller 承担）；每连接读写缓冲 4KB 上限 | 单实例按 20w 连接规划（能力上限 30w~50w，见 §6.2-A） |
| 背压丢弃 | ws-gateway 按连接 QuoteBuffer 丢旧保新（每 symbol 仅留最新）+ KlineCh(4)/AlertCh(256) 有界队列 | 行情可丢旧，预警不丢 |
| 异步化 | notify 全异步 IO；异步 `FewshotRepo` 飞轮入库；并发 `/readyz` | 尾延迟可控 |

## 6. 高并发（HC）设计

### 6.1 并发模型分层

```
接入并发:  APISIX 限流(IP/用户级令牌桶) → 业务服务无状态水平扩(HPA)
连接并发:  ws-gateway 集群承接长连接, 客户端↔实例映射存 Redis, 扩容靠重连再平衡
计算并发:  Kafka 分区数(24) = Flink source 并行度; keyBy(market+symbol) 保证局部有序
推送并发:  每 symbol 的扇出在 market-worker 分片处理; 固定 ws_push 通过 gateway_slot 路由
数据并发:  CK 分布式表分片读写; PostgreSQL 读写分离
```

### 6.2 WebSocket 推送链路（百万连接设计，核心）

#### A. 连接层选型对比（谁都能扛，选生态和团队栈）

| 技术栈 | 单机能力 | 评价 | 结论 |
|---|---|---|---|
| **Go（标准库 net + netpoller）** | 30w~50w/节点（goroutine/conn，~10KB 栈） | 生态好、开发快、GC 在大连接数下需调优（GOGC/GOMEMLIMIT）；可换 gnet（event-loop）压内存 | **采纳（默认）** |
| Java Netty | 50w~100w+/节点（epoll + pooled ByteBuf + ZGC） | C1M 实战案例最多（Twitter/推送厂商）；JVM 调优门槛高，与 Go 服务双栈 | 采纳（备选，单机密度优先时切） |
| smart-socket | 尚可 | 国产轻量 AIO，社区/生产案例远少于 Netty/Go，生态成熟度弱 | 否决 |
| C/Envoy 定制 | 最高 | 开发成本不成比例 | 否决 |

> 关键认知：**百万连接不是语言问题，是内核参数 + 内存预算 + 集群架构问题**。Go/Netty 都能在单机压到 50w+，集群化后语言差异被稀释；选型看团队栈（本团队 Go/Java 双栈，选 Go）。

#### B. 单机 C1M 内核与内存预算（每 ws-gateway 节点）

```
内核参数（节点级 tuning，进部署基线）:
  fs.file-max / nofile          ≥ 1,048,576（ulimit -n）
  net.core.somaxconn            = 65535
  net.ipv4.tcp_max_syn_backlog  = 65535
  net.core.rmem_max/wmem_max    = 16MB
  net.ipv4.tcp_rmem/wmem        = 4096 87380 16777216（自动缓冲，空闲连接仅占几KB）
  net.ipv4.tcp_mem              按页调整为机器内存 ~5%
  net.ipv4.tcp_keepalive_time   = 600
  TCP_DEFER_ACCEPT + TCP_NODELAY
```

| 每连接内存项 | 预算 |
|---|---|
| 内核 socket（idle 自动缓冲收缩后） | ~8KB |
| 用户态读/写缓冲（上限 4KB，池化） | ~8KB |
| goroutine 栈 + 连接状态（userId/订阅表/限速器） | ~12KB |
| **合计/连接** | **~28KB** |
| **单节点 20w 连接** | **~5.6GB + 常规开销 → 16GB 节点作为连接层基线** |

**集群规模**：100w 连接按 20w/工作实例规划，部署 **6 个工作实例 + 2 个故障冗余实例**（双可用区打散）；扩容不改变协议和 Topic。

#### C. 分级推送策略（百万连接下扇出削峰的关键）

连接分三级（客户端声明 + 服务端按页面可见性动态调整）：

> 实现现状（审计注记）：本表"页面可见性分级"为规划态**未实现**；现行按**套餐权益差频**
> （v1.0/ADR-040/ADR-041：free 10s / vip 3s，docs/product/02-plans-and-channels.md §3.4），分级维度从"客户端可见性"
> 演进为"套餐档位"，扇出削峰目标不变。下表保留为后续大规模阶段可见性分级的扩展设计。

| 级别 | 行情推送 | 告警推送 | 占比假设（1M 在线） |
|---|---|---|---|
| QUOTE_FULL（前台盯着行情） | 500ms 合并帧 | 实时 | 10%（10w） |
| QUOTE_SLOW（后台/App 切走） | 2s 合并帧，仅自选前 20 | 实时 | 30%（30w） |
| ALERT_ONLY（退订行情） | 无 | 实时 | 60%（60w） |

扇出数学（最坏情形：全部 5000 活跃标的同时跳价）：

```
每实例扇出 = Σ(本级连接 × 本级帧率 × 帧大小)
  = 20w×(10%FULL: 2fps×2.5KB + 30%SLOW: 0.5fps×1KB)   # 20w/工作实例（6 工作+2 冗余，100w÷6）
  ≈ 20w × 0.65KB/s ≈ 130MB/s ≈ 1.04Gbps/实例
集群 egress(6 工作实例) ≈ 6.2Gbps → 万兆网络可承载
对比不做分级：1M×2fps×2.5KB = 40Gbps（不可行）→ 分级是必要条件
```

#### D. 订阅与路由（原设计保留，规模验证）

```
[订阅] 客户端 ──subscribe(symbols)──▶ ws-gateway
        └─ 本地 connTable 注册; Redis: sub:{userId}, conn:{userId}→gatewayId (TTL心跳×3)
[扇出] market-worker: 消费 tick_raw → 合并窗口默认 200ms（可调）→ 查 gwsubs:{gatewayId}(订阅聚合)
        → 按 gateway_slot 路由写固定 ws_push（只投给需要该 symbol 的实例）
[推送] ws-gateway 手动消费自己持有的固定分区 → 本地 connTable 反向索引过滤 → 批量合并帧下发
        ├─ 单连接限速 ≤20 帧/s; QuoteBuffer 丢旧保新（每 symbol 仅留最新一条）
        └─ alert 走独立高优队列，绝不丢弃
```

Redis 容量验证：1M `sub:{userId}` + 1M `conn:{userId}` + 8 个聚合 Set ≈ 数 GB，3主3从分片后轻松。notify 告警路由按 conn:{userId} 批量 MGET，告警速率（~1k 事件/s）远低于该读压力。

#### E. 重连风暴防护（百万连接 HA 的头号敌人）

1. 客户端：指数退避 1s→60s **+ 全连接 0~5s 随机抖动**（打散 1M 重连波）；
2. TLS 握手成本：1M 重连 × ECDHE ≈ 1ms CPU/次 → 集群需 ~16 核分钟；**启用 TLS session ticket 复用**（重连握手降 ~80% CPU）；
3. 服务端：连接接入采用**恒速准入**（token bucket，如 5w 新连接/s/集群），超出排队重试；
4. LB：慢启动（slow-start）+ 连接耗尽（conn drain）梯度切流；新实例 readiness 门控后才接收；
5. 认证复用：重连使用短期 ticket（握手时免完整 JWT 校验，防认证层被打爆）。

#### F. 扩缩容

新 ws-gateway 实例 → 注册 gateway_id 并租约固定 `ws_push` 槽位、手动消费对应分区；客户端重连由 LB 分流 → Redis 路由更新。缩容由 **SIGTERM 触发 hub.DrainAll 下发 `sys.drain`**（K8s preStop 仅宽限等待，见 [deploy/k8s/README.md](../../deploy/k8s/README.md)）→ 客户端主动重连 → 释放槽位 → 优雅退出（60s 宽限）。HPA 指标：**连接数 + CPU 70%**（"内存双驱动"为规划态），不创建动态 Topic。

> 内存预算 vs 清单：本节 ~28KB/连接为 20w 连接/16GB 节点的**扩容目标预算**；dev K8s 清单
> ws-gateway limit 已按 v1.0.0 调至 2Gi（开发与中小规模基线配置），连接层扩容时按本预算上调节点规格。

### 6.3 限流体系（三级）

| 层级 | 机制 | 参数 |
|---|---|---|
| 网关 | APISIX limit-count（IP 维度防滥用基线） | **120 req/60s/IP**（≈2/s，现行配置）；per-user/API 维度配额为后续按需演进项 |
| 服务 | 进程内并发帽 + 熔断（ai-query LLM 网关 max_concurrency/日配额；notify 渠道 CircuitBreaker）；Sentinel 未引入（规划态） | AI 类并发 10、全局日配额 2000；渠道全局/单用户日额度可配 |
| 连接 | ws-gateway 单连接消息速率 + 订阅数上限 | ≤ 20 帧/s，≤ 200 symbol/连接 |

### 6.4 洪峰削峰

1. 开盘/急跌场景告警爆发：alert_event 流量脉冲 → notify 消费速率恒定，多余堆积在 Kafka（天然缓冲）；
2. 推送侧按用户配额整形，防止瞬时打满 ws-gateway；
3. 压测场景：模拟源可注入「开盘脉冲」（10 倍速率持续 30s）验证削峰。

## 7. 存储设计与中间件规模匹配

### 7.1 各中间件在链路中的位置（谁在热路径，谁不在）

| 中间件 | 是否热路径 | 规模压力 | 结论 |
|---|---|---|---|
| **Redis Cluster** | ✅ 是（连接路由/订阅/快照） | 1M conn/sub 键 + gwsubs 聚合，数 GB | **百万连接的核心依赖**，3主3从起步，扩分片；客户端心跳 TTL 容忍单分片故障 |
| Kafka | ✅ 是（tick/扇出） | 10w msg/s，6MB/s | 压力极低，瓶颈不在 MQ |
| **PostgreSQL 18** | ⚠️ 仅告警链路（alert-inbox 落库） | 写速率=告警事件速率（≤~1k/s，受 notify 消费速率整形，批量写）；其余为规则 CRUD/用户/策略雷达/记录分页读 | 在告警路径上但写入有界且可重试（落库失败走 notify_retry 不丢）；主从 + 读写分离足够，无需替换 |
| **ClickHouse 26.8** | ❌ 否（入库异步 / 选股快照兜底） | 10w 行/s 批量写入 + 宽表查询，与 WS 连接数无关 | market-worker 攒批，可滞后可重放；挂了只影响历史/选股查询（故障域隔离） |
| APISIX | ✅ 是（REST/WSS 入口） | 公网 TLS 终止、边缘 JWT/限流和 Upgrade 代理 | ws-gateway 复核 WS token 并做业务授权 |

> 澄清常见疑问："百万连接是否要换掉 PostgreSQL/ClickHouse？"——**连接层瓶颈只在 ws-gateway + Redis + 出口带宽**；PostgreSQL 仅在告警投递路径（写入速率=事件速率，有界且可重试），ClickHouse 不在任何推送热路径上，规模匹配无需变更。

### 7.2 存储分工

| 存储 | 数据 | 关键设计 |
|---|---|---|
| ClickHouse 26.8 | tick 明细、K 线（全周期）、日频指标/评分宽表、90 天 `alert_event_detail` 归档 | Distributed + ReplicatedMergeTree；按月/年分区；`ReplacingMergeTree(ingest_version)`；minmax 跳数索引；TTL（tick 12m / kline 5y / indicator & score 3y / alert 90d） |
| PostgreSQL 18 | 用户、规则、策略雷达、多端点、分组、告警简要记录、市场/标的元数据、最新评分快照 | CloudNativePG 主从流复制；原生 JSONB / UUIDv7；`pg_trgm` GIN 模糊索引 |
| Redis 8.2 | 快照 `{market}:{symbol}`；订阅关系；连接映射；限流/冷却计数 | K8s `RedisReplication` + `RedisSentinel`（百万连接场景扩 Cluster 分片）；快照 TTL 1 天滚动 |

**边界**：PostgreSQL 不存高频 tick 时序；Redis 不存历史；CK 不直接对前端暴露；未来跨多维表 BI 可在外部按需通过 Doris External Catalogs 挂载 ClickHouse/PG，不在主仓库维护独立分析库。

## 8. 资源隔离（K8s namespace）

| namespace | 内容 | 保障 |
|---|---|---|
| ns-realtime | hq-gateway（含 RUM）、market-worker（推送+CK入库+可插拔计算）、Kafka、Flink（`flink` 模式） | 资源 requests=limits，最高优先级，禁止其它负载抢占 |
| ns-push | ws-gateway、notify（含 Outbox 中继） | 独立资源池 |
| ns-query | biz-service、APISIX | 与实时隔离 |
| ns-ai | ai-query（选股 + 统一四维评分） | 可独立扩缩容与熔断 |
| ns-offline | 补数、日频指标/评分 CronJob、压测控制器 | BestEffort，可牺牲 |

## 9. 多市场扩展

1. 所有消息（Protobuf）、所有表、所有 Redis key 强制携带 `market` 字段；
2. 新增市场 = 新增 hq-gateway 实例 + 市场字典配置（时区、交易时段、最小变动单位），上层零改动；
3. Flink 窗口参数由广播流下发的市场元数据驱动，不硬编码 A 股交易时间；
4. 模拟源支持生成 `HK/US/CRYPTO` 假想数据用于多市场扩展性实验。

## 10. 安全设计

1. 公网仅暴露 APISIX（443）；Kafka/CK/PostgreSQL/Redis/Flink UI 全部内网；
2. 传输：公网 TLS 在 APISIX 终止，APISIX 到 ws-gateway 使用受控 Upgrade 代理和内网 TLS；
3. 认证：APISIX 做边缘 JWT 校验，ws-gateway 在 Upgrade 阶段复核短期 access token 或一次性 `tk_` 票据，并执行市场/标的授权；单用户并发连接数上限已落地：`ws-gateway` 通过 `WS_GATEWAY_MAX_CONNS_PER_USER`（代码默认 `10`，`.env.example` 示例 `5`，超限返回 HTTP `429`）强制限制，并叠加 APISIX `/ws` 路由 `limit-conn: 100/IP` 防护；
4. 授权：订阅 ACL——用户只能订阅白名单市场/标的；管理 API 走 RBAC + 独立域名；
5. 限流三级（§6.3）+ 多租户演进预留：网关（limit-count）、连接（订阅数 ≤200、帧率 ≤20fps）、业务（进程内并发帽/日配额）；
6. 公式沙箱（规划态）：表达式白名单函数 + 资源限制（CPU/时长）+ 禁止系统调用；
7. 推送内容安全：告警内容服务端渲染，客户端不解释执行；API 响应统一 `code/msg/data` 防 JSON 劫持；
8. 依赖安全：镜像扫描（trivy）、依赖审计 CI 门禁、secrets 用 K8s Secret + 外部密管（不进 git）；
9. 审计：规则变更、登录、管理操作全量入 Loki（不可抵赖排查）；
10. DDoS 预案：云 LB 层 IP 限速 + APISIX 黑白名单；恒速准入天然吸收连接型攻击（slowloris 由握手超时 + 准入队列防御）。

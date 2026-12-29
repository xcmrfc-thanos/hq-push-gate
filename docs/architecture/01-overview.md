# hq-push-gate 智析平台 — 项目总览

> 版本：`v1.0.0`（2026-12 定型；架构决策以 [07-adr.md](./07-adr.md) 与 [06-slo-and-baseline.md](./06-slo-and-baseline.md) 为准）
> 定位：**AI 智能选股（AIQuery）+ 策略雷达与多端点 Hooks 订阅推送 + 高并发实时行情扇出平台**
> 终端：PC Web + H5 移动端 + Admin 运维台（React 19 Monorepo，见 [web/README.md](../../web/README.md)）

## 1. 一句话描述

> 以 **AIQuery 智能选股** 与 **Hooks 订阅/策略雷达** 为双核，构建 **4 个 Go 服务**精简实时矩阵：多源行情接入与 RUM 上报（`hq-gateway`）→ Kafka `4.4` 流总线 → **可插拔实时规则与 1m K 线计算引擎**（`MARKET_WORKER_COMPUTE_MODE=go|flink`：`market-worker` 内置 Go 引擎默认用于 Compose/`dev-desktop`，Apache Flink `2.3.1` 用于 `staging`/`prod`）→ `notify`（内置 Outbox 中继、72h 可靠投递与多端点 Hooks）及 `market-worker` + `ws-gateway` 实时扇出的全链路闭环；历史时序、选股宽表与 90 天 `alert_event_detail` 归档统一落 ClickHouse `26.8`，热状态落 Redis `8.2`，OLTP 与 Outbox 落 PostgreSQL `18`。

## 2. 系统简图

```text
 行情源(东财实时 + Baostock 回填 + sim)         PC Web / H5 / Admin (React 19)
            │                                          │
            ▼                                 APISIX 3.21 网关 + TLS / 限流
hq-gateway (:23021, Go, FailoverSource + RUM)    │                  │
            │                        /api/v1/ai/* & /scores/*   /api/*  &  /ws
            ▼                                    │                  │
      Kafka 4.4 (KRaft)                ai-query (Python 3.13)   biz-service (SB 4.1.4 + rule-core)
   ┌────────┼────────┐                           │                  │
tick_raw  rule_bcast alert_event        CK 宽表 / LLM / 3MB 快照 PG 18 (Outbox / 策略雷达 / 权限)
   │        │        │                                              │
   ▼        ▼        ▼                                              ▼
market-worker (:23022, Go)                notify (:23023, Go, 内置 Outbox 中继 + 多端点 Hooks)
  ├─ 200ms 合并刷 Redis + 64槽 ws_push      └─ alert-inbox 72h / USER_DATA_DELETE 进程内执行
  ├─ CK 批量入库 (tick/kline/90d alert)             │
  └─ 可插拔计算引擎 go | Flink 2.3.1 (flink)         ▼
                                             ws-gateway (:23024, Go, 64 分片 Hub + ws-ticket)
ClickHouse 26.8 (时序/选股/90d 告警归档)  +  Redis 8.2 (热快照/租约)  +  PostgreSQL 18 (OLTP)
```

## 3. 核心技术指标

| 维度 | 指标 | 目标值 |
|---|---|---|
| 吞吐 | tick 处理能力 | ≥ 10 万条/秒 持续 |
| 延迟 | 预警端到端（源→客户端收到） | P50 < 500ms，P99 < 2s |
| 并发 | WebSocket 长连接 | 架构目标 **100 万**（见 [06-slo-and-baseline.md](./06-slo-and-baseline.md) 与 [04-capacity-and-perf.md](./04-capacity-and-perf.md)） |
| 查询 | 行情/K线查询 | ≥ 1 万 QPS（缓存命中率 > 90%） |
| AI 选股 | 全市场宽表筛选 | ~3 MB 内存快照亚毫秒级；CK 宽表回源 10~50ms（`stock_snapshot_latest` + `stock_daily_indicator`） |
| 数据 | 时序存储规模 | 百亿~千亿行（CK 分片 + S3 冷归档演进设计） |
| 可用性 | 整体 SLO | 99.9%，核心链路 MTTR < 5min |
| 扩展 | 水平扩展线性度 | Flink / WS 网关 / 查询服务扩容加速比 ≥ 0.7 |

## 4. 双核心能力与业务边界

### 4.1 核心采纳能力

| 模块 | 定位 | 核心组件与文档 |
|---|---|---|
| **AIQuery 智能选股与评分** | 核心 | `services/ai-query`（Python `3.13` + FastAPI）：~3 MB 进程内快照、20 类白名单条件、16 种排序、14 项过滤、30 天频次预览、多轮对话追问、统一四维客观评分（`GET /api/v1/scores/{market}/{symbol}?days=30`、`POST /api/v1/scores/batch`）与 OTLP/HTTP 追踪导出；见 [01-ai-screener-and-hooks.md](../product/01-ai-screener-and-hooks.md) |
| **策略雷达与多端点 Hooks** | 核心 | `services/biz-service` + `services/rule-core` + `services/notify`（`:23023`，内置 Outbox 中继与 `USER_DATA_DELETE` 进程内处理）：单表 `user_webhook_endpoint` 多端点、12 个统一模板变量、DND 静默、突发聚合、端点健康度监控、72h 补拉 ACK 与 SSRF 防护 |
| **实时行情扇出与可插拔计算** | 核心 | `hq-gateway`（`:23021`，`FailoverSource` + `/api/v1/rum`）+ `Kafka 4.4` + `market-worker`（`:23022`，200ms 合并扇出 + CK 批量入库 + `MARKET_WORKER_COMPUTE_MODE=go|flink`）+ `Flink 2.3.1`（`flink` 模式：`KeyedCoProcessFunction` + `ProtoTypeSerializer`）+ `ws-gateway`（`:23024`，64 分片 + `ws-ticket`） |
| **数据与存储分层** | 核心 | PostgreSQL `18`（原生 `BOOLEAN`/`JSONB`/UUIDv7）、ClickHouse `26.8`（含 `stock_daily_score` 与 90d `alert_event_detail` 归档表）、Redis `8.2`（K8s `RedisReplication` + `RedisSentinel`）；未来多维 BI 可通过外部 Catalogs 按需挂载 |
| **全链路可观测与供应链安全** | 核心 | 纯 W3C `traceparent` + OTel Collector → Tempo + Prometheus（4 份规则文件）+ Loki/Alloy + `hq-gateway` `/api/v1/rum` + 11 镜像不可变发版矩阵 |

### 4.2 明确边界（不做清单）

- **不做**：实盘交易、下单撮合、内存订单簿、资金托管、收益预测或投资建议。
- **商业化定位**：套餐配额、权益差频与 AK/SK 开放平台作为完整技术与风控闭环交付，不接真实支付收款。
- **免责声明**：所有行情展示、技术指标与 AI 汇总输出均不构成投资建议。

## 5. 文档地图（三大活跃域，总入口见 [docs/README.md](../README.md)）

| 文档 | 目录域 | 内容 |
|---|---|---|
| [README.md](../../README.md) | 仓库根 | 快速开始、四条主链路速查、门禁校验与目录结构 |
| [02-system-architecture.md](./02-system-architecture.md) | `architecture/` | 分层架构、四条主链路数据流、高可用/高性能/高并发专题设计 |
| [03-data-and-contracts.md](./03-data-and-contracts.md) | `architecture/` | Protobuf、Kafka Topic、PG/CK DDL（含 90d `alert_event_detail`）、REST API、WS 协议、幂等与回放 |
| [04-capacity-and-perf.md](./04-capacity-and-perf.md) | `architecture/` | 容量推算、集群规格与压测基准场景 |
| [05-security-and-api.md](./05-security-and-api.md) | `architecture/` | 报文信封、错误码注册表、鉴权矩阵、AK/SK 防重放协议 |
| [06-slo-and-baseline.md](./06-slo-and-baseline.md) | `architecture/` | 冻结架构基线、资源档位、投递语义与验收口径 |
| [07-adr.md](./07-adr.md) | `architecture/` | ADR-001 ~ ADR-048 关键技术决策、演进边界与 `v1.0.0` 定型记录 |
| [08-adr-v1-perf-scoring.md](./08-adr-v1-perf-scoring.md) | `architecture/` | ADR-049 ~ ADR-053：3 MB 快照、四维评分、迁移规范、精简 4-Go 拓扑与可插拔计算引擎 |
| [01-ai-screener-and-hooks.md](../product/01-ai-screener-and-hooks.md) | `product/` | AIQuery 与策略雷达/多端点 Hooks 核心产品方案与演进边界 |
| [02-plans-and-channels.md](../product/02-plans-and-channels.md) | `product/` | 套餐配额、权益差频矩阵、多渠道投递与开放平台设计 |
| [ops/README.md](../ops/README.md) | `ops/` | 部署交付、边缘安全合规、可观测性与故障演练/值班 Runbook |

### 角色化阅读路径

| 角色 | 建议路径 |
|---|---|
| 新加入的工程师 | [README.md](../../README.md) → [01-overview.md](./01-overview.md) → [02-system-architecture.md](./02-system-architecture.md) → [03-data-and-contracts.md](./03-data-and-contracts.md) |
| 前端 / 接入开发 | [web/README.md](../../web/README.md) → [03-data-and-contracts.md](./03-data-and-contracts.md) → [05-security-and-api.md](./05-security-and-api.md) |
| 运维 / SRE | [ops/README.md](../ops/README.md) → [deploy/k8s/README.md](../../deploy/k8s/README.md) → [06-slo-and-baseline.md](./06-slo-and-baseline.md) |
| 架构评审 | [04-capacity-and-perf.md](./04-capacity-and-perf.md) → [07-adr.md](./07-adr.md) → [08-adr-v1-perf-scoring.md](./08-adr-v1-perf-scoring.md) |

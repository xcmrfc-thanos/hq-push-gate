<div align="center">

<p align="center">
  <img src="docs/assets/banner.apng" width="100%" alt="hq-push-gate 智析平台"/>
</p>

# 智析平台 · hq-push-gate

**多源行情接入 · 流式计算 · 条件预警 · 秒级实时推送**

[![Go](https://img.shields.io/badge/Go-1.27.4-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev)
[![Java](https://img.shields.io/badge/Java_17%2F21-Flink_1.20.5-E6526F?style=for-the-badge&logo=apacheflink&logoColor=white)](https://flink.apache.org)
[![Kafka](https://img.shields.io/badge/Kafka-流总线-231F20?style=for-the-badge&logo=apachekafka&logoColor=white)](https://kafka.apache.org)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-18-4169E1?style=for-the-badge&logo=postgresql&logoColor=white)](https://www.postgresql.org)
[![ClickHouse](https://img.shields.io/badge/ClickHouse-OLAP-FFCC01?style=for-the-badge&logo=clickhouse&logoColor=black)](https://clickhouse.com)
[![Redis](https://img.shields.io/badge/Redis-8-DC382D?style=for-the-badge&logo=redis&logoColor=white)](https://redis.io)
[![React](https://img.shields.io/badge/React-19-61DAFB?style=for-the-badge&logo=react&logoColor=black)](https://react.dev)
[![Kubernetes](https://img.shields.io/badge/K8s-生产拓扑-326CE5?style=for-the-badge&logo=kubernetes&logoColor=white)](https://kubernetes.io)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue?style=for-the-badge&logo=apache&logoColor=white)](LICENSE)

[![Version](https://img.shields.io/badge/Version-v0.2.0-2563EB?style=flat-square)](CHANGELOG.md)
[![B16–B24](https://img.shields.io/badge/主干-B16~B24_全合入-10B981?style=flat-square)](docs/12-商业产品路线图.md)
[![U0–U2](https://img.shields.io/badge/U0~U2-功能全量落地-10B981?style=flat-square)](docs/07-设计基线与验收口径.md)
[![ADR](https://img.shields.io/badge/ADR-47_项决策-8B5CF6?style=flat-square)](docs/03-架构决策记录-ADR.md)
[![E2E](https://img.shields.io/badge/E2E-29_quotes_+_2_alerts_闭环-10B981?style=flat-square)](docs/12-商业产品路线图.md)

`≥ 100K tick/s` · `预警 P99 < 2s` · `WS 百万连接` · `查询 ≥ 1 万 QPS`

> 以上为设计目标，实测口径见 [docs/07 §9](docs/07-设计基线与验收口径.md)

**文档**：[docs/](docs/00-总览.md) ｜ **基线**：[docs/07](docs/07-设计基线与验收口径.md) ｜ **路线图**：[docs/12](docs/12-商业产品路线图.md) ｜ **变更日志**：[CHANGELOG.md](CHANGELOG.md)

</div>

---

## 📖 目录

[✨ 亮点](#-亮点) ｜ [🏗️ 总体架构](#️-总体架构) ｜ [⚡ 实时主链路](#-实时主链路) ｜ [🎯 设计指标](#-设计指标) ｜ [🧩 服务矩阵](#-服务矩阵) ｜ [🗺️ 演进路线](#️-演进路线) ｜ [🎟️ 权益矩阵](#️-行情权益矩阵) ｜ [📁 仓库结构](#-仓库结构) ｜ [🚀 快速开始](#-快速开始) ｜ [🔌 端口规划](#-端口规划) ｜ [📈 K 线回填](#-k-线回填) ｜ [🤖 AI 选股](#-ai-智能选股) ｜ [☁️ K8s 拓扑](#️-k8s-生产拓扑) ｜ [🧪 压测](#-压测) ｜ [⚙️ 环境变量](#️-环境变量) ｜ [📚 文档地图](#-文档地图) ｜ [⚠️ 免责声明](#️-免责声明) ｜ [📄 许可证](#-许可证)

## ✨ 亮点

- 🛰️ **多源行情接入** — 东财快照 / MiniQMT / 内置模拟源 / HTTP 被动接入四路并存，自动容灾切换；协议清洗、Protobuf 标准化；Kafka 瞬断后指数退避自愈（1s→30s），网关进程不退出。
- ⚡ **Flink 流式计算** — K 线窗口聚合、TA-Lib 技术指标、**百万规则 KeyedState 匹配**；broadcast 流秒级热更新规则；防抖冷却 + at-least-once 幂等；2 JM HA。
- 🚀 **快照扇出引擎** — quote-push 内存聚合最新价，200ms 合并窗口刷 Redis 热快照，固定槽位路由扇出至 `ws_push`；K 线闭合独立消费组推送，订阅即回补当前 bar。
- 📡 **海量长连接** — ws-gateway 连接上限/服务端 ping/keepalive/SIGTERM 摘流与 preStop 优雅下线（运行时默认上限 20 万，K8s 2Gi 预算配置 5 万并可通过 env/overlay 调整），HPA 按连接数弹性扩缩；订阅/心跳/背压/分级推送全链路内建。
- 🎟️ **行情权益门控** — free/vip 差频推送（10s vs 3s）+ K 线周期白名单；Redis 套餐缓存 + 5 分钟在线复核，降级与封号下一周期自动生效。
- 💌 **可靠投递语义** — alert-inbox 状态机（PENDING/SENT/ACKED/EXPIRED）；ACK 确认 + 断线 cursor 补拉；四渠道适配器（邮件/IM/短信/Webhook）带熔断和指数退避重试，失败进可观测死信。
- 🛡️ **开放平台** — AK/SK 接入 + 防重放签名；应用 CRUD + WS ticket 换取；边缘 JWT 门控；`/open/v1` 独立告警订阅面向第三方开放。
- 💳 **商业化闭环** — 套餐/配额/计量/`user_vip` 写路径（grant、到期降级、planOf 回填）全链路实现；管理端可视化运营。
- 🤖 **AI 智能选股** — LLM 网关多渠道配置化；NL2Condition 白名单条件模型（防幻觉、数值有界）→ 参数化 SQL 查 ClickHouse；支持价格/涨跌幅/成交量/成交额/涨跌幅区间五类条件自然语言解析；few-shot 数据飞轮越用越准；结果缓存 30 分钟。
- 🔒 **安全加固** — BCrypt(cost=12) 口令哈希；JWT access/refresh 双 token + jti 吊销（access 黑名单 + refresh uid→hash 白名单）；WS ticket GETDEL 原子防重放；outbox 幂等投递；PostgreSQL 18 主键统一 UUIDv7（`uuidv7()`，标准带横线字符串）防枚举与并发撞键。
- 🧪 **工程质量** — CI 四门禁（Go/Java/Python/Web）+ Gitee Go CD（13 镜像、Trivy/SBOM/cosign）；buf/Protobuf 契约冻结 + ADR 治理；PostgreSQL 18 / ClickHouse 版本化迁移与加固；Prometheus/Grafana 告警 + Loki/Alloy 日志 + OTel/Tempo 链路 + blackbox 拨测 + RUM。

## 🏗️ 总体架构

<p align="center">
  <img src="docs/assets/architecture.apng" width="100%" alt="系统总体架构"/>
</p>

七层拓扑自上而下：**客户端 → APISIX 边缘 → Go/Java 服务群 → Kafka 流总线 → Flink 实时计算 → 分层存储 → 可观测底座**。所有实时数据流经 Kafka 总线削峰解耦，计算、扇出、落库三条支路互不阻塞、独立水平扩展。

## ⚡ 实时主链路

<p align="center">
  <img src="docs/assets/pipeline.apng" width="100%" alt="实时主链路与延迟预算"/>
</p>

```text
行情源 → hq-gateway → Kafka(tick_raw) → Flink → alert_event → notify → ws-gateway → 客户端(ACK)
行情源 → Kafka(tick_raw) → quote-push → Redis 快照 + ws_push 槽位 → ws-gateway → 客户端
行情源 → Kafka(tick_raw) → quote-push(snapshot_kline) → K 线扇出 + kline:cur 回补 → ws-gateway → 客户端
行情源 → Kafka(tick_raw) → ingest-worker → ClickHouse（异步，可滞后）
```

E2E 联调已实测闭环：**29 quotes + 2 alerts + 2 acks**（源 → 计算 → 告警 → 投递 → ACK 全链路打通）。

## 🎯 设计指标

| 维度 | 指标 | 目标值 |
|---|---|---|
| 吞吐 | tick 持续处理能力 | **≥ 10 万条/秒**（benchmark-small 验收口径，docs/07 §9） |
| 延迟 | 预警端到端（源 → 客户端） | P50 < 500ms，**P99 < 2s**；价格类规则架构预算 400ms |
| 并发 | WebSocket 长连接 | **100 万**（docs/07 §3）；单机实测 300 连接收 13.4 万推送 |
| 查询 | 行情 / K 线 QPS | ≥ 1 万（缓存命中率 > 90%） |
| 存储 | 时序明细规模 | 百亿~千亿行（CK 分片 + S3 归档） |
| 可用性 | 整体 SLO | 99.9%，核心链路 MTTR < 5min |
| 扩展性 | 水平扩容加速比 | Flink / ws-gateway / 查询服务 ≥ 0.7 |

## 🧩 服务矩阵

| 组件 | 技术栈 | 职责 | 扩展方式 |
|---|---|---|---|
| hq-gateway | Go | 多源容灾、协议解析、清洗标准化、发布 tick_raw | 按市场/数据源加实例 |
| quote-push | Go | 最新价内存聚合、200ms 合并刷 Redis、quote/K 线双路扇出 | 加实例（symbol 分片） |
| notify | Go | alert-inbox 投递状态机、四渠道适配（mail/im/sms/webhook）、熔断重试死信 | 加实例 |
| ws-gateway | Go | 海量 WSS 长连接、订阅管理、权益门控差频、心跳/背压 | 加实例 + 客户端重连再平衡 |
| ingest-worker | Go | 独立消费 tick_raw/snapshot 写 CK、死信重放 | 加实例 |
| outbox-publisher | Go | Outbox 事务投递 → rule_bcast，规则秒级热更新下发 | 加实例 |
| biz-service | Java 21 · Spring Boot 3.5 | 用户/规则/分组/告警、套餐 VIP、开放平台 AK/SK、查询编排 | 加 pod |
| Flink Job | Java 17 · Flink 1.20.5 | K 线窗口、TA-Lib 指标、百万规则 KeyedState 匹配、防抖冷却 | 加 TaskManager（2JM HA） |
| ai-query | Python · FastAPI | NL2Condition、选股回归集、few-shot、CK 参数化筛选 | 单实例 |
| APISIX | ×2 | 唯一公网入口：JWT、限流、WSS 透传、AK/SK 防重放 | 加节点 |
| pc-web / h5 | React 19 | To-C 双端行情/告警/K 线（AntD / AntD Mobile + KLineCharts） | 静态托管 + CDN |
| admin | React 19 · Vite | 管理端：渠道配置、用户套餐运营、LLM 网关配置 | 静态托管 |

## 🗺️ 演进路线

| 阶段 | 主题 | 状态 |
|---|---|---|
| **U0** 启动（0~1k） | 全链路打通 · 开发环境 · 基础压测 | ✅ E2E 闭环实测 |
| **U1** 内测（1k~5k） | 渠道可运营 · 契约加固（B16~B17） | ✅ 已完成 |
| **U2** 小规模生产（5k~10k） | 能收费、能开放、能扛故障（B18~B24） | ✅ 功能全量落地 |
| **U3** 增长 | 规模化验证 · benchmark 全量口径集群验收 | 🔄 验收口径已冻结（docs/07 §9）；集群实测待执行 |

B16~B24 已全部合入主干，逐分支交付明细见 [docs/12 §2](docs/12-商业产品路线图.md)。

## 🎟️ 行情权益矩阵

WS 行情通道按 `user_vip.plan_type` 差频（per-conn 合并帧，丢旧保新）：

| 用户类型 | quote 合并帧间隔 | kline 周期档位 |
|---|---|---|
| free | **10s** | 仅 `kline@1m` |
| vip1~vip3 | **3s** | `kline@1m/3m/5m/15m/30m/60m/1d` 全周期 |

- 数据源：Redis `user_vip:{id}`（TTL 5min），biz-service 写路径同步，ws-gateway 只读免打库；
- sub 门控：free 订阅 `kline@3m+` 的 channel 被权益白名单忽略；每 5min 按在线用户复核，降档自动生效；
- 3s/10s 仅实时流，不落 CK（ADR-041）。

## 📁 仓库结构

| 目录 | 内容 |
|---|---|
| `proto/` | 公共消息契约（buf 生成，`make proto-gen`） |
| `packages/` | Go 共享包（contract、kafkax、obs、configx、httpx、secretx 等）+ 前端共享（@hq/api-client、@hq/web-core） |
| `services/` | hq-gateway、quote-push、notify、ws-gateway、ingest-worker、outbox-publisher、biz-service（Java）、rum-collector |
| `flink/` | Flink 规则/K 线作业（Java 17 · Flink 1.20.5） |
| `apps/` | pc-web（React 19 + AntD + KLineCharts）、h5（React 19 + AntD Mobile）、admin（管理端） |
| `bench/` | tick 模拟源、WS 压测客户端 |
| `deploy/` | docker-compose（U0）、k8s、APISIX、初始化脚本 |
| `migrations/` | PostgreSQL 18 / ClickHouse 版本化迁移 |
| `observability/` | Prometheus / Grafana / Alertmanager / Loki+Alloy / OTel Collector + Tempo / blackbox 配置 |
| `scripts/` | K 线回填、对账、迁移 apply、备份/恢复、契约同步 |
| `ai-query/` | AI 智能选股（NL2Condition + runner + 回归集，FastAPI） |
| `docs/assets/` | banner / 架构图 / 主链路图（SVG 矢量源文件 + APNG 动图 + 2x PNG 静帧） |

## 🚀 快速开始

### 前置要求

| 依赖 | 版本 | 说明 |
|---|---|---|
| Go | **1.27.4** | `go version` 确认；go.mod 锁定 1.27.4 |
| JDK | **21** | biz-service 编译目标 21；flink 模块目标 17（JDK 17/21 均可构建）。Windows 注意 `JAVA_HOME` 是否指向正确版本 |
| Node | **24.x** | 前端/管理端需要（`node -v`） |
| Python | **3.12** | 回填/对账/AI 脚本；Windows 用 `py -3`，Linux/macOS 用 `python3` |
| buf + protoc-gen-go | 最新 | `make proto-gen` 前置，安装见 `scripts/install-tools.sh` |

### 行情最小链路（无需 Flink / biz-service）

> 💡 **4C8G 单机/个人轻量模式**（不启 Kafka/Flink/APISIX，专注 AI 选股 + 策略雷达 + 多端点 Hooks）：执行 `make up-lite`，详见 [deploy/LITE-单机轻量部署指南.md](deploy/LITE-单机轻量部署指南.md)。

```bash
# 1. 启动基础设施（PostgreSQL 18、Redis 8、Kafka、ClickHouse + Topic 初始化）
docker compose -f deploy/docker-compose.yml up -d

# 2. 生成契约代码（首次）
make proto-gen
scripts/sync-proto.sh   # 同步契约到 Flink 模块

# 3. 启动核心服务（4 个终端）
make run-hq-gateway
make run-quote-push
make run-notify
make run-ws-gateway

# 4. 注入模拟行情
make run-tick-source

# 5. 启动前端（可选）
make web-install
make web-dev-pc   # http://localhost:23031
make web-dev-h5   # http://localhost:23032
```

### 验证

```bash
# Redis 出现热快照键
docker exec hq-push-gate-redis-1 redis-cli --scan --pattern 'snap:*' | head -3
# quote-push 消费计数持续增长
curl -s http://127.0.0.1:23022/metrics | grep quote_push_ticks_consumed_total
# WS 客户端收帧（free 档 10s 差频）
go run ./bench/ws-bench/cmd/ws-bench -users 3 -symbols 5 -duration 15s
```

### 完整告警链路（Flink + biz-service）

<details>
<summary>展开</summary>

```bash
# 启动 Flink
docker compose -f deploy/docker-compose.yml --profile flink up -d
make flink-build && make flink-submit

# 启动 biz-service（JDK 21）
cd services/biz-service && mvn spring-boot:run   # 端口 23026

# 造压测用户与规则（见「压测」节）
```

之后重跑 ws-bench，输出 `alerts` / `acks` 非 0 即全链路闭环。
</details>

### WS 协议

```text
ws://localhost:23024/ws?token=...
C→S {"type":"sub","symbols":["A_SHARE:600000"]}    # 也可 channels:["kline@1m"]
C→S {"type":"ping"}                                 # 30s 心跳
S→C {"type":"quote","data":[{symbol,last,pct,vol,ts}]}
S→C {"type":"kline","data":{symbol,period,begin_ts,open,high,low,close,volume,amount}}
S→C {"type":"alert","data":{deliveryId,eventId,ruleId,symbol,title,detail,ts}}
C→S {"type":"ack","deliveryId":"..."}              # 断线后 GET /api/v1/alerts?cursor= 补拉
```

## 🔌 端口规划

| 段 | 分配 |
|---|---|
| 23001–23020 | 基础设施：PostgreSQL 18 23001 · Redis 8 23002 · Kafka 23003 · CK 23004/23005 · Flink UI 23006 · Prometheus 23007 · Grafana 23008 · Alertmanager 23009 · APISIX 23010/23011/23012 · Doris 23013/23014 |
| 23021–23027 | 业务服务：hq-gateway 23021 · quote-push 23022 · notify 23023 · ws-gateway 23024 · outbox-publisher 23025 · biz-service 23026 · ingest-worker 23027 |
| 23030–23043 | 观测/边缘：Flink JM metrics 23030 · Flink TM metrics 23031 · 前端 dev pc-web 23031/h5 23032（本机） · Kafka Exporter 23033 · OTel Collector 23034/23035 · Tempo 23036 · Loki 23037 · Alloy 23038 · blackbox 23039 · status-page 23040 · ai-query 23041 · node-exporter 23042 · rum-collector 23043 |

### APISIX 边缘网关（U1）

```bash
docker compose -f deploy/docker-compose.yml --profile edge up -d apisix
# 入口：http://localhost:23010 / https://localhost:23011（WSS，自签证书需 -k）
# /api/* 无 token → 401；/ws Upgrade → 转发；/internal/* → 403
```

开发证书：运行 `scripts/gen-dev-cert.sh` 生成 `deploy/apisix/certs/dev.crt / dev.key`，将 PEM 内容粘贴进 `deploy/apisix/apisix.yaml` 的 `ssls.cert/key`（standalone 模式只接受 PEM 字符串）。

## 📈 K 线回填

```bash
# 近 5 交易日 1m K 线（不复权）
py -3 scripts/backfill/eastmoney_1m.py --symbols 600519,000001 --days 5
# 5m 深历史（断点续传）
py -3 scripts/backfill/baostock_5m.py --codes sh.600519 --start 2011-01-01
# 全市场标的元数据
py -3 scripts/backfill/sync_symbol_meta.py
# 每日 15:30 对账
py -3 scripts/reconcile/kline_reconcile.py --symbols 600519 --days 10
```

- REST：`GET /api/v1/quote/kline?market=&symbol=&period=&start=&end=&limit=`，period 15/30/60/1440 由 1m 滚动聚合
- 前端 ChartPage：REST 历史首屏 + WS 实时 bar 聚合
- U0 单节点引擎：非复制 `ReplacingMergeTree(ingest_version)`，查询不依赖 FINAL

## 🤖 AI 智能选股

```bash
pip install -r ai-query/requirements.txt
py -3 -m uvicorn app.main:app --host 127.0.0.1 --port 23041   # 工作目录 ai-query/
```

- 配置：根目录 `.env` 的 `LLM_*`（OpenAI 兼容接口，支持火山方舟/siliconflow/qwen/deepseek）
- `POST /api/v1/ai/query {"q":"股价大于8元涨幅超过3%"}`：自然语言 → 白名单条件（PRICE_ABOVE/BELOW/RANGE、PCT_CHANGE/RANGE、VOLUME_ABOVE/BELOW、AMOUNT_ABOVE）→ 参数化 SQL → ClickHouse 实时筛选
- 组合条件：`all/any` 嵌套最多 2 层，单组最多 10 个条件
- 解释模式：无法匹配的问题（如"什么是 MACD"）返回解释文字而非报错
- few-shot 数据飞轮：解析成功自动回写正样本，UNKNOWN 回流待标注，越用越准
- 边缘路由：`POST /ai/query`（APISIX 重写，边缘 JWT + 30/min 限流）

## ☁️ K8s 生产拓扑

`deploy/k8s/`：命名空间/配额/优先级、无状态服务（Deployment + HPA + PDB + 反亲和，ws-gateway 按连接数扩缩 + drain 缩容）、有状态组件 Operator CR（Strimzi/Altinity/Flink/Redis）、对账 CronJob、APISIX Ingress。安装顺序与前置 Operator 见 `deploy/k8s/README.md`。

## 🧪 压测

```bash
# 开启 bench 总关（HQ_BENCH_ENABLED=true）
curl -X POST -H "X-Internal-Token: dev-internal-token" -H "Content-Type: application/json" \
  -d '{"rate":3000}' http://127.0.0.1:23026/api/v1/admin/bench/tick-source   # 调压
curl -X POST -H "X-Internal-Token: dev-internal-token" -H "Content-Type: application/json" \
  -d '{"count":50}' http://127.0.0.1:23026/api/v1/admin/bench/users          # 造用户
curl -X POST -H "X-Internal-Token: dev-internal-token" -H "Content-Type: application/json" \
  -d '{"userId":1,"count":500}' http://127.0.0.1:23026/api/v1/admin/bench/rules  # 造规则

# WS 压测
go run ./bench/ws-bench/cmd/ws-bench -users 300 -symbols 5 -duration 40s -secret dev-jwt-secret
```

benchmark-small 全量口径（10 万 tick/s / 10 万连接 / 100 万规则）在 U3 集群按 docs/07 §9 执行。

## ⚙️ 环境变量

各服务使用统一前缀（`HQ_GATEWAY_*`、`QUOTE_PUSH_*`、`NOTIFY_*`、`WS_GATEWAY_*`、`INGEST_*`、`OUTBOX_PUB_*`），默认值面向本机 Compose，见各服务 `internal/config/config.go`。

### 内置行情源（hq-gateway）

`HQ_GATEWAY_SOURCE` 控制进程内主动拉取源（HTTP 被动接入 `/ingest/ticks` 始终可用）：

| 值 | 说明 |
|---|---|
| `off`（默认） | 不启用内置源，仅被动接入 |
| `sim` | 内置随机游走模拟源；`SIM_RATE`/`SIM_BATCH`/`SIM_SYMBOLS` |
| `eastmoney` | 东财免费快照轮询（免账号）；`EAST_INTERVAL`/`EAST_SYMBOLS`/`EAST_MIN_GAP` |

```bash
HQ_GATEWAY_KAFKA_BROKERS=localhost:23003 HQ_GATEWAY_SOURCE=eastmoney \
  go run ./services/hq-gateway/cmd/hq-gateway
```

东财源自带防封：请求最小间隔 + 失败指数退避（封顶 5min）；主域限流时自动切 push2delay 镜像；Kafka 瞬断后退避重启，网关不退出。生产主力源为 MiniQMT/商用源（docs/09 §5.1）。

## 📚 文档地图

| 文档 | 内容 |
|---|---|
| [00-总览](docs/00-总览.md) | 项目定位、技术指标、业务边界、文档导航 |
| [01-需求规格说明书](docs/01-需求规格说明书.md) | 功能/非功能需求、PC/H5 功能矩阵、量化指标 |
| [02-总体架构设计](docs/02-总体架构设计.md) | 分层架构、数据流、高可用/高性能/高并发专项 |
| [03-架构决策记录-ADR](docs/03-架构决策记录-ADR.md) | 47 项关键决策及取舍理由（含 ADR-047 演进边界） |
| [04-数据模型与接口契约](docs/04-数据模型与接口契约.md) | Protobuf、Kafka Topic、PostgreSQL/CK DDL、REST API、WS 协议、事件契约/幂等/回放原则（§9） |
| [05-容量规划与性能压测方案](docs/05-容量规划与性能压测方案.md) | 容量推算、集群规格、6 类压测场景 |
| [06-部署方案与演进路线](docs/06-部署方案与演进路线.md) | Compose 开发环境 → K8s 生产拓扑、里程碑 |
| [07-设计基线与验收口径](docs/07-设计基线与验收口径.md) | 冻结架构、资源档位、协议语义与验收边界 |
| [08-工程实施与仓库规范](docs/08-工程实施与仓库规范.md) | 启动流程、分阶段实施、Git 目录与命名规范 |
| [09-最终规划与技术选型](docs/09-最终规划与技术选型.md) | 分阶段最终拓扑、同品种选型理由、架构演进边界（§3.8） |
| [10-商业化与通知渠道设计](docs/10-商业化与通知渠道设计.md) | 渠道层/商业层/开放层设计、套餐配额、权益矩阵 |
| [11-接口与安全规范](docs/11-接口与安全规范.md) | 报文信封、错误码、鉴权矩阵、AK/SK 防重放协议 |
| [12-商业产品路线图](docs/12-商业产品路线图.md) | 计划 vs 实际审计、U 阶段落位、B16~B24 分支收官 |
| [13-生产就绪清单](docs/13-生产就绪清单.md) | 分域缺口巡检记录（接入/数据/可观测/安全合规）与架构演进待办 |
| [14-AI选股与Hooks订阅核心演进方案](docs/14-AI选股与Hooks订阅核心演进方案.md) | AIQuery + Hooks 双核定位、三阶段演进、历史规划收口与架构演进边界（§6） |

> 架构演进边界速查：分层存储职责（PostgreSQL 18 / ClickHouse / Redis 8 / Kafka / S3，Doris 可选归档）、OceanBase / StarRocks / Doris 评估触发条件、Aeron / UDP Multicast / SBE / FPGA / RDMA / 内存撮合非目标见 [ADR-047](docs/03-架构决策记录-ADR.md) 与 [docs/09 §3.8](docs/09-最终规划与技术选型.md)；上述未采用组件当前均不在仓库依赖中。

## ⚠️ 免责声明

- **做的**：行情查看、指标计算、条件预警、智能分组、消息推送、AI 筛选。
- **不做**：实盘交易、买卖点推荐、资金托管。商业化模块（套餐/配额/开放平台）为技术实现交付物，不实际运营收费。
- 数据源使用开源免费接口与内置模拟负载生成器，无行情版权依赖。所有输出仅为数据展示与条件触达，**不构成投资建议**。

## 🛠️ 开发约定

规范入口：仓库根 `CLAUDE.md`（`AGENTS.md` 为符号链接），细则在各归属文档。

- 首次检出执行 `make setup` 安装 pre-commit（gofmt / Biome / 拒绝凭据文件），再 `npm ci`；
- 公共协议、Topic、告警 ID 语义为冻结项，变更必须新增 ADR（docs/07 §10）；
- 分支 `<type>/<主题>`，提交 `<type>(scope): <中文摘要>`，快进合并保持线性历史；
- 合并前：`make check`（buf lint + gofmt + go.mod 整洁 + vet + test）+ `npm run check && npm run typecheck && npm test`，CI 四门禁全绿。

## 📄 许可证

本项目基于 [Apache-2.0](LICENSE) 协议开源，第三方组件与数据源权益归各自权利人所有。  
行情数据来自公开免费接口与内置模拟源，平台输出不构成任何投资建议（详见[免责声明](#️-免责声明)）。

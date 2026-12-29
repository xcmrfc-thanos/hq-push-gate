# 容量规划与性能压测方案

> 项目：hq-push-gate 智析平台 | 版本：v1.0.0（容量规划与压测基准） | 生产压测与容量规划基准
>
> 环境和验收统一口径见 [06-slo-and-baseline.md](./06-slo-and-baseline.md)。

## 1. 容量模型

### 1.1 输入假设（模拟源可编程设定）

业务规模按注册用户和峰值在线连接双指标分档；详细阶段定义和扩容触发条件见 [06-slo-and-baseline.md](./06-slo-and-baseline.md) §4。

| 参数 | 基准值 | 压测峰值 |
|---|---|---|
| 标的数 | 5,000（A 股规模） | 5,000 |
| tick 速率 | 3 万条/s（快照级均值） | 10 万条/s（含 30s×10 倍脉冲） |
| 活跃预警规则 | 10 万条 | 100 万条 |
| WS 并发连接 | 10 万 | benchmark-large 单独验证 100 万（分级：10w→50w→100w） |
| 行情查询 QPS | 1,000 | 10,000 |
| 历史数据灌入 | AKShare 全市场日线+分钟线 + 模拟回填 | 百亿行（模拟） |

### 1.2 数据量推算

资源约束下的 benchmark-small 只验证实时链路和 10 万连接；百亿行数据与百万连接属于独立 benchmark-large/离线实验，不在同一套 8C16G 小集群中同时验收。benchmark-large 至少提供 8 个专用 8C16G WS 节点和 2 个 8C16G 压力源节点。

```
tick 行数/年  = 速率 × 交易日秒数
             = 30,000/s × 14,400s × 250 日 ≈ 1,080 亿行/年（峰值模型）
存储(压缩后)  ≈ 1,080e8 × 20B ≈ 2.2 TB/年
3 年累计量    ≈ 6~7 TB（热 1 年 ≈2.2TB 于 CK，TTL 12 个月滚动；更冷归档 S3）
```

> 说明：原文"百亿/3年"对应快照级行情；逐笔级模拟可达千亿行。架构按 10^11~10^12 行设计（CK 水平分片 + 分区 + TTL + S3 归档），基准灌入规模取 100~500 亿行验证查询性能随数据量的变化。

### 1.3 其它容量

| 项 | 推算 |
|---|---|
| Kafka tick_raw 流量 | 10w msg/s 按消息体、协议头和 RF=3 实际测量；6 MB/s 仅为裸 payload 下界 |
| Flink 规则状态 | 100w 规则 × ~200B ≈ 200MB（RocksDB），checkpoint 增量秒级 |
| ws_push 扇出 | 5000 活跃 symbol × 8 网关实例 ÷ 0.5s = 8w msg/s |
| PostgreSQL 18 规则表 | 100w 行 + 索引 < 1GB |
| Redis 快照 | 5000 symbol × 1KB = 5MB + 订阅关系（10w 用户×50 symbol）≈ 数百 MB |
| `ai-query` 内存全市场快照 | ~5,000 标的 × 不可变 `StockRow` ≈ **~3 MB / Pod**（2s Redis 热刷 + 5m/事件 PG/CK 温刷，ADR-049） |
| `biz-service` 连接池与调度 | Hikari `maximum-pool-size: 20`；`RadarScheduler` `FOR UPDATE SKIP LOCKED` + JDK 21 虚拟线程并发（默认 `32`）+ 5s 去重缓存 |
| 前端首屏包优化 | Admin 7 个懒加载 Tab（首屏 chunk `957 kB → 112 kB`）；PC/H5 rAF 批处理 `upsertQuotes` + 逐行 `useQuote` 记忆化 |

## 2. 集群规格（基准压测环境，10~15 台 8C16G）

| 组件 | 规格 | 部署 |
|---|---|---|
| K8s master | 3×4C8G | 独立小节点（或托管） |
| Kafka | 3 broker（8C16G 混部 ns-realtime） | RF=3 |
| Flink（`flink` 模式） | 2 JM(ha) + 4~8 TM（各 4C8G） | on K8s（`go` 模式可省） |
| ClickHouse | 2 分片 × 2 副本（各 8C16G + 500G SSD） | 混部或独立（含 90d `alert_event_detail`） |
| PostgreSQL 18 | 1主2从（4C8G，CloudNativePG） | 同步/流复制 |
| Redis | `RedisReplication` + `RedisSentinel`（百万连接扩 3 主 3 从 Cluster） | 每分片 4G |
| APISIX | 2×2C4G | ns-query |
| ws-gateway | benchmark-small：按 10 万总连接配置；benchmark-large：8 个专用 8C16G 节点承载 6×4C16G 工作实例 + 2 个冗余实例，单实例按 20 万规划 | ns-push，双可用区打散 |
| biz-service / notify(+Outbox) / market-worker / hq-gateway(+RUM) | 各 2~4×2C4G | HPA |
| 模拟源/压测控制器 | 2~4×4C8G | ns-offline，与被测集群资源隔离 |

## 3. 压测工具链（内建，ADR-012）

| 工具 | 用途 |
|---|---|
| sim-tick-generator | 模拟行情源：标的数/速率/脉冲/价格游走（GBM 可复现，固定随机种子） |
| ws-client-simulator | Go 编写，单进程 5w 连接（多协程）；**100w 连接需 8 pods × 12.5w**，每 pod 独立 IP（规避 64k 临时端口上限：1M 连接 ≥ 16 源 IP）；订阅 profile 可配（10% FULL / 30% SLOW / 60% ALERT_ONLY，匹配分级推送模型） |
| user/rule seeder | 批量注册压测用户、灌入规则（按 symbol 热点分布 zipf 可配） |
| k6 / wrk2 | REST 查询压测（开环模式测尾延迟） |
| Chaos Mesh | 故障注入（kill/网络分区/IO 打满） |
| Prometheus + Grafana | 全指标采集，实验期间快照存档 |

> 实现现状注记：上表为目标态工具链。已落地：`scripts/bench/tick-source`（模拟源，配合 `scripts/load/run-tick-source.sh`）、`scripts/bench/ws-bench`（WS 客户端，配合 `scripts/load/run-ws-bench.sh`）、admin `/api/v1/admin/bench/users|rules` 造数与 `deploy/k8s/chaos/`（3 类 Chaos Mesh 清单及 [chaos.md](../ops/runbooks/chaos.md)）。GBM 固定种子、脉冲档、多 pod 独立源 IP 分级压测及 k6/wrk2 REST 压测仍属后续扩展项（待目标集群安装 Chaos Mesh 后执行全矩阵演练）。

### 3.1 实验 → 依赖就绪映射（哪些现在能跑）

| 实验 | 依赖能力 | 就绪状态 |
|---|---|---|
| S1/S2/S5 主干 | tick-source 调压、admin bench 造数、ws-bench | ✅ 已落地 |
| S3 主干 | ws-bench 多实例 + 独立源 IP/多 pod | ⚠️ 单进程已验证（smoke 300 连接/13.4 万推送）；profile 分级与多 pod 独立 IP 为规划态 |
| S3a 单机密度 | Go GC 调优对照（GOGC/GOMEMLIMIT） | ✅ env 可配 |
| S3b 重连风暴 | 实例kill 注入 | ✅ 已演练（MTTR 9s 实测） |
| S3c 长稳 / S6 全矩阵 | Chaos Mesh 原生编排、长稳环境 | ❌ 规划态（当前手动 kill 演练） |
| S4 ClickHouse 查询基准 | ClickHouse `kline_local` / 宽表分区裁剪 | ✅ 已就绪（无常驻 Doris） |
| REST 压测 | k6/wrk2 | ❌ 未引入（可用 wrk/ab 等现成工具替代） |

### 3.2 基准压测通则（统计与可复现性规范）

- **重复与口径**：每组 ≥3 次（S6 ≥5 次），报 P50/P95/P99 与均值±标准差，不单点采信；
- **基线/对照**：S1 以 1w tick/s 档为基准外推点；S2 以 10w 规则档为基准档（对照 50w/100w 规则档）；
  S3 以"不分级全量推送 40Gbps 反事实模型"（[02-system-architecture.md](./02-system-architecture.md) §6.2-C 扇出数学）为基线，以 28KB/连接、
  10Gbps egress 为资源对照线；S4 以缓存未命中（冷查）为对照；S5 以 1 实例为基准点；
- **环境快照**：每次实验归档 git commit、模拟源随机种子（tick-source 现为时间种子，GBM 固定
  种子落地后实验完全可复现）、拓扑版本（compose/K8s manifest hash）、机器规格。

## 4. 压测基准场景（S1 ~ S6）

### S1 吞吐实验

- 变量：tick 速率 1w → 5w → 10w → 15w/s（阶梯升压，每档持续 10min）
- 观测：Flink 各算子反压、Kafka lag、ingest 写入速率、CK 写入延迟
- 指标：**最大稳定吞吐**（无持续反压上限）；验证 ≥ 10w/s

### S2 端到端延迟实验

- 打点：生成器写 `gen_ts` → 逐段透传（gateway/kafka/flink/notify/ws_push）→ 客户端回传 `recv_ts`，客户端 NTP 同步 + 时钟偏移校正（同机房可忽略）
- 变量：负载档位 × 规则量（10w/50w/100w）
- 输出：延迟分解瀑布图 + P50/P95/P99 曲线；验证 P99 < 2s（价格类规则）

### S3 并发连接实验

benchmark-small 验证 10 万连接；benchmark-large 验证百万连接。两者分别记录实测值，不将 small 的资源数据外推为 large 的实测结果。

- 变量：连接数 10w → 50w → **100w**（与 ADR-014/[04-capacity-and-perf.md](./04-capacity-and-perf.md) §2 分级序列统一；每档稳定 15min）；订阅 profile 按分级模型（10% FULL/30% SLOW/60% ALERT_ONLY）
- 观测：ws-gateway 内存/CPU（对照 28KB/连接预算）、连接-内存线性度、推送帧速率、集群 egress（对照 10Gbps 上限）、Kafka ws_push 吞吐、Redis 路由读写延迟
- 专项子实验：
  - S3a 单机密度：单实例按 20w 规划并记录连接-内存曲线与 GC 停顿（Go GOGC/GOMEMLIMIT 调优前后对比）
  - S3b 重连风暴：kill 1 实例（按实际承载连接数）→ 验证恒速准入 + 抖动退避，保留窗口内告警可补拉，集群无级联雪崩
  - S3c 长稳：100w 连接 + 分级推送持续 2h，内存无泄漏、FD 稳定
- 输出：连接容量曲线、egress 实测 vs 分级模型推算、重连恢复时间线

### S4 查询性能实验

- 变量：缓存命中率（冷/热）、数据量（10/100/500 亿行）、并发（1k→1w QPS）
- 输出：缓存命中 P99 < 10ms 验证；ClickHouse minmax 跳数索引与分区裁剪效果（扫描行数对比）；缓存命中率-吞吐曲线

### S5 扩展性实验

- 变量：Flink TM 1→2→4→8；ws-gateway 2→4→8；ingest 1→2→4
- 固定：负载 10w tick/s
- 输出：**加速比曲线**（目标线性度 ≥ 0.7）；Kafka 分区再平衡开销记录

### S6 故障演练（混沌）实验

- 场景：[02-system-architecture.md](./02-system-architecture.md) §4.2 故障矩阵全量执行，每项 5 次取均值
- 输出：MTTR 分布、告警丢失数（目标 0）、数据丢失数（ingest 死信计数）、客户端恢复时间线图
- 亮点实验：**kill Flink 全部 TM** → 验证 checkpoint 恢复后规则状态完整（100w 规则版本对账一致）

## 5. 基准报告图表清单

| 图表 | 内容 |
|---|---|
| 图1 | 延迟分位数曲线（P50/P95/P99）随吞吐变化 |
| 图2 | 端到端延迟分解瀑布（各环节占比） |
| 图3 | 水平扩展加速比曲线（3 类组件） |
| 图4 | 10w WS 连接下资源占用与推送成功率时间线 |
| 图5 | 故障注入恢复时间线（MTTR 标注） |
| 图6 | 缓存命中率与查询吞吐/延迟关系 |
| 表1 | 组件容量实测 vs 设计目标对照 |

## 6. 通过标准（验收线）

| NFR | 验收方法 | 通过线 |
|---|---|---|
| NFR-1 | S1 | ≥ 10w tick/s 稳定 30min |
| NFR-2 | S2 | P99 < 2s |
| NFR-3 | S3 | 差频契约实测：free 10s / vip 3s 帧间隔（v1.0 已单机实证，集群口径随 S3 复测） |
| NFR-4/4a | S4 | Redis 命中 P99 < 10ms；≥ 1w QPS 且缓存命中率 > 90% |
| NFR-5/6 | S3 + seeder | small：10w 连接/100w 规则；large：100w 连接/100w 规则 |
| NFR-5a | S3b | 故障实例连接在保留窗口内 100% 可补拉，且无级联雪崩 |
| NFR-5b | S3 | 分级/差频下集群 egress ≤ 10Gbps（100w 连接档） |
| NFR-8 | S6 | 单组件 MTTR < 5min |
| NFR-9 | S6 | 服务端事件丢失 0，保留窗口内客户端可补拉 100% |
| NFR-10 | S5 | 线性度 ≥ 0.7 |
| NFR-7/11/12/13 | — | 工程验收项，以 [06-slo-and-baseline.md](./06-slo-and-baseline.md) §9 为准 |

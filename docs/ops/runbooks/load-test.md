# 压测方案与结果归档（S1–S6）

本文档对应 `docs/architecture/04-capacity-and-perf.md` 提供可执行的压测计划、运行脚本与结果归档模板。工具链使用仓库内建 `scripts/bench/tick-source`、`scripts/bench/ws-bench` 与 admin bench 造数接口；混沌实验见 `docs/ops/runbooks/chaos.md`。

## 1. 工具与脚本

| 能力 | 入口 | 说明 |
|---|---|---|
| 模拟 tick 源 | `scripts/load/run-tick-source.sh`（`make load-tick-source`） | 调 `scripts/bench/tick-source` 向 `hq-gateway /ingest/ticks` 批量灌 tick；支持 `--rate` / `--duration` / `--gateway-url` / `--symbols` / `--batch-size` |
| WS 压测客户端 | `scripts/load/run-ws-bench.sh`（`make load-ws-bench`） | 调 `scripts/bench/ws-bench` 建立并发 WS 连接并订阅/ACK；支持 `--addr` / `--users` / `--symbols` / `--duration` / `--secret` / `--channels` |
| 造用户/规则 | admin API（`HQ_BENCH_ENABLED=true`） | `POST /api/v1/admin/bench/users`、`POST /api/v1/admin/bench/rules`、`POST /api/v1/admin/scripts/bench/tick-source`（见 README 压测节） |
| 故障注入 | `deploy/k8s/chaos/` + `docs/ops/runbooks/chaos.md` | Pod kill / 网络延迟 / 网络分区 |

### 1.1 快速命令

```bash
# 前置：服务与 Kafka/PG/Redis/CK 已启动；biz-service 开启 HQ_BENCH_ENABLED=true

# 造用户/规则（本地 compose 默认内部 token）
curl -X POST -H "X-Internal-Token: dev-internal-token" -H "Content-Type: application/json" \
  -d '{"count":50}' http://127.0.0.1:23026/api/v1/admin/bench/users
curl -X POST -H "X-Internal-Token: dev-internal-token" -H "Content-Type: application/json" \
  -d '{"userId":1,"count":500}' http://127.0.0.1:23026/api/v1/admin/bench/rules

# S1/S2：tick 阶梯压测（每档 60s，示例 1000 → 5000 → 10000）
scripts/load/run-tick-source.sh --rate 1000  --duration 60 --output artifacts/load/s1-1k.log
scripts/load/run-tick-source.sh --rate 5000  --duration 60 --output artifacts/load/s1-5k.log
scripts/load/run-tick-source.sh --rate 10000 --duration 60 --output artifacts/load/s1-10k.log

# S3/S3b：WS 并发压测（示例 300 连接；集群规模按多实例拆分）
scripts/load/run-ws-bench.sh --users 300 --symbols 5 --duration 40s \
  --secret dev-jwt-secret --output artifacts/load/s3-300.log

# K8s dev-desktop 全链路（hq-gateway 开 sim 源）
kubectl -n ns-realtime port-forward svc/ws-gateway 23024:23024 &
scripts/load/run-ws-bench.sh --addr ws://127.0.0.1:23024/ws --users 1000 --duration 60s
```

> 多 pod / 多源 IP：100 万连接需按 `docs/architecture/04-capacity-and-perf.md` §2/§3 以 8 pods × 12.5w 拆分，每 pod 独立源 IP 规避临时端口上限；仓库内脚本为单进程入口，K8s 侧按 pod 参数化运行。

## 2. 压测计划矩阵

| 场景 | 变量档位 | 持续/重复 | 观测指标 | 通过线（docs/architecture/04-capacity-and-perf.md §6） |
|---|---|---|---|---|
| S1 吞吐 | tick 1w / 5w / 10w / 15w/s | 每档 10min（小集群可先 60s 冒烟） | Flink 反压、Kafka lag、ingest 写入速率、CK 写入延迟 | ≥10w tick/s 稳定 30min |
| S2 端到端延迟 | 负载档 × 规则 10w/50w/100w | ≥3 次 | gen_ts→recv_ts 分解、P50/P95/P99 | P99 < 2s（价格类规则） |
| S3 并发连接 | 10w → 50w → 100w（small/large 分开记录） | 每档稳定 15min | ws-gateway 内存/CPU、连接-内存线性度、帧速率、egress、Kafka ws_push、Redis 路由延迟 | small：10w 连接/100w 规则；large：100w 连接 |
| S3a 单机密度 | GOGC/GOMEMLIMIT 对照 | ≥3 次 | 连接-内存曲线、GC 停顿 | 单实例按 20w 规划 |
| S3b 重连风暴 | Chaos Mesh pod-kill 1 实例 | ≥5 次 | MTTR、补拉成功率、级联情况 | 保留窗口内 100% 可补拉、无雪崩、MTTR < 5min |
| S3c 长稳 | 100w 连接 + 分级推送 | 2h | 内存/FD 稳定、无泄漏 | 无持续增长/泄漏 |
| S4 查询性能 | 冷/热缓存 × 数据量 10/100/500 亿行 × 1k→1w QPS | ≥3 次 | Redis 命中 P99、吞吐、扫描行数 | 命中 P99 < 10ms、≥1w QPS、命中率 >90% |
| S5 扩展性 | Flink TM 1→2→4→8；ws-gateway 2→4→8；ingest 1→2→4 | ≥3 次 | 加速比 | 线性度 ≥ 0.7 |
| S6 故障矩阵 | `deploy/k8s/chaos/` 3 类实验 | 每项 ≥5 次 | MTTR 分布、告警丢失数、数据丢失数、恢复时间线 | 单组件 MTTR < 5min、服务端事件丢失 0 |

## 3. 环境快照（每次实验必须填写）

```yaml
experiment_id: S1-2026xxxx-01
date: 2026-xx-xx
operator: <name>
git_commit: <git rev-parse HEAD>
branch: <branch>
topology_manifest_sha256: <find deploy/k8s deploy/docker-compose*.yml -type f | sort | xargs shasum -a 256 | shasum -a 256>
cluster:
  provider: <compose | docker-desktop | kind | k3s | cloud>
  nodes: <count × cpu/mem>
  k8s_version: <kubectl version>
  chaos_mesh_version: <helm list -n chaos-mesh>
workload:
  replicas: {hq-gateway: 2, ws-gateway: 4, biz-service: 2, ingest-worker: 2}
  hpa: {ws-gateway: "4-16", biz-service: "2-8"}
simulator:
  tick_rate: <ticks/s>
  tick_symbols: <n>
  ws_users: <n>
  ws_channels: <quote|kline@1m|quote@3s>
  random_seed_note: "tick-source 当前为时间种子；固定种子落地后记录种子值"
```

## 4. 结果归档模板

> 每次实验复制本节到 `外部压测归档或 MR 摘要`（或 MR 描述/论文附录）；大体积原始日志、Prometheus 快照、Grafana 截图上传对象存储/制品库，仓库仅提交摘要与可复现参数（遵循 仓库工程规范 禁止提交大体积压测结果）。

```markdown
### <experiment_id> — <场景标题>

- **日期/操作人**：
- **环境快照**：见 §3（commit / 拓扑 hash / 节点规格 / 副本与 HPA）
- **参数**：
- **重复次数**：<n>（S6 ≥5，其余 ≥3）

#### 汇总指标

| 指标 | 基线 | 实测均值 ± 标准差 | P50 | P95 | P99 | 目标 | 结论 |
|---|---|---|---|---|---|---|---|
| 吞吐（tick/s） | | | | | | ≥ 100000 | |
| 端到端延迟（ms） | | | | | | P99 < 2000 | |
| Kafka lag（条） | | | | | | 可控/追平 | |
| Flink 反压 | | | | | | 无持续反压 | |
| ws-gateway 内存/连接 | | | | | | ≤ 28KB/连接 | |
| 集群 egress（Gbps） | | | | | | ≤ 10Gbps | |
| 错误/丢失（条） | | | | | | 0 | |
| MTTR（s） | | | | | | < 300 | |

#### 异常与结论

- 观察到的异常/告警：
- 瓶颈定位（CPU/内存/网络/存储/GC/反压）：
- 是否通过验收线：
- 后续调优项与负责人：

#### 产物链接

- 原始日志/快照（对象存储路径）：
- Grafana 面板时间范围：
- Chaos 实验清单（如适用）：
```

## 5. 采集与复现要求

- 每次实验前记录 `git rev-parse HEAD`、`kubectl kustomize` 渲染结果 hash、节点规格与副本/HPA 配置；
- 指标以 Prometheus 为准（`deploy/observability/prometheus.yml` + Grafana），实验期间固定时间窗并导出快照；
- 重复 ≥3 次（S6 ≥5 次），报告均值 ± 标准差与 P50/P95/P99，不单点采信；
- 压测期间不得同时运行其他重负载任务；多组实验之间清理模拟数据/等待 Kafka lag 归零；
- 所有压测参数与结果摘要写入 PR 描述/论文附录，原始大文件不入库。

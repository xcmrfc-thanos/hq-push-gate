# ADR 续篇：v1.0.0 性能架构、客观评分、精简拓扑与可插拔计算引擎（ADR-049 ~ ADR-053）

> 上接 [07-adr.md](./07-adr.md)（ADR-001 ~ ADR-048）。为保持单文档 `<= 600` 行，自 ADR-049 起在本续篇登记。

---

## ADR-049：`ai-query` 3 MB 内存全市场快照 + L0 确定性解析器（不引入 ES / Doris 承担实时选股）

- **状态**：已采纳并落地（2026-12-29）
- **背景**：A 股全市场约 `5,000 ~ 5,300` 只标的。旧路径在每次选股/筛选或策略雷达扫描时，都需将自然语言送往外部 LLM 并向 ClickHouse 发起跨表查询与 PG `symbol_meta` 二次装配，在高频条件筛选、策略雷达批量扫描（每 2s 轮询）与多轮追问下同时承受 LLM 延迟/费用与 OLAP 并发压力。部分方案建议引入 Elasticsearch 或常驻 Apache Doris 来加速多维筛选。
- **决策**：
  1. **进程内 3 MB 不可变快照（`MarketSnapshotStore`）**：在 `services/ai-query` 启动时将 PostgreSQL `symbol_meta LEFT JOIN symbol_score_latest`、ClickHouse `stock_daily_indicator` 与 Redis `snap:{market}:{symbol}` 合并为不可变 `@dataclass(frozen=True, slots=True)` 的 `StockRow` 列表（约 5,000 只标的仅占 **~3 MB** 内存），通过**原子引用替换**实现无锁读；
  2. **冷热双周期刷新 + 主动失效接口**：Redis 行情热字段每 **2s**（`AI_SNAPSHOT_HOT_INTERVAL_S`）按 500 标的块管道 `HGETALL` 刷新；PG/CK 温数据每 **5m**（`AI_SNAPSHOT_WARM_INTERVAL_S`）全量重建；日终评分任务完成后经内部接口 `POST /internal/v1/ai/cache/refresh`（`X-Internal-Token` 鉴权）触发即时刷新；
  3. **L0 确定性快速解析器（`fast_parser.py`）**：在调用 LLM 前先经纯规则正则/词典确定性解析高频结构化问句，命中即跳过外部 LLM 调用，降低首字延迟并节省配额；
  4. **配套缓存与弹性修复**：`/ai/chat` 结果缓存、异步 `FewshotRepo` 飞轮入库、15 分钟频次预览缓存（`ex=900`）、并发 `/readyz` 探针，以及 `ClickHouseCircuit` 捕获 `BaseException`（确保 `asyncio.CancelledError` 释放 `HALF_OPEN` 探针）；
  5. **明确不引入 ES / 常驻 Doris**：针对 ~5,300 只标的行级过滤与排序，纯内存顺序扫描耗时亚毫秒级，远低于任何外部搜索引擎或分布式 MPP 数据库的网络 RTT；ES/Doris 会额外引入数据同步延迟、双写一致性与数 GB 常驻内存负担。
- **代价/约束**：多副本 `ai-query` 各自持有一份 ~3 MB 快照，温数据变更（如元信息/日评分）在未调用 `/internal/v1/ai/cache/refresh` 时存在最多 5 分钟最终一致窗口；仅当标的规模量级跃迁两个数量级以上（百万级文档全文检索或跨多维度亿级表实时 Join）时再重新评估外部检索引擎/MPP。

---

## ADR-050：日频四维客观评分引擎与零诱导合规边界

- **状态**：已采纳并落地（2026-12-29）
- **背景**：用户希望在选股宽表、个股 K 线与移动端行情中快速对比多维度公开数据表现，但平台严格定位为行情分析、筛选与消息触达工具，**不构成投资建议**，且严禁引入黑盒 LLM 主观打分或倾向性结论。
- **决策**：
  1. **纯统计、零 LLM 的日频四维引擎（`scripts/daily/compute_daily_scores.py`）**：盘后定时任务（K8s CronJob 工作日 `18:00` Asia/Shanghai）完全基于公开历史与行情数据执行 1%/99% Winsorize 缩尾与横截面分位排名（`0..100`）：
     - **基本面（`fundamental`）**：行业内（同业 ≥ 5 只，否则全市场）ROE、PE_TTM、PB 分位 + 市值稳定性 + 非 ST 标识；
     - **资金面（`capital`）**：1/3/5 日主力净流入与占比、`vol_ratio_5d`、`turnover_rate` 分位（数据源 `symbol_fundflow_daily` + `stock_daily_indicator`）；
     - **消息面（`news`）**：近 7 日公告/事件分类计数（基线 `50.0`，`+6.0 / -8.0` 截断至 `[0, 100]`）并附最多 5 条原文引用（数据源 `symbol_event_daily`）；
     - **历史股性（`behavior`）**：近 120 个交易日波动率、最大回撤、平均振幅、涨停天数与成交量稳定性，显式标注 `nature: "neutral_style_profile"`（中性风格画像，不代表方向预测）；
  2. **双存储分层与统一接口落地**：历史曲线写入 ClickHouse `stock_daily_score`（3 年 TTL，按 `(market, toYYYYMM(date))` 分区）；最新快照写入 PostgreSQL `symbol_score_latest`（支撑全市场榜单排序）；查询面统一收口于 `services/ai-query` 的 **`GET /api/v1/scores/{market}/{symbol}?days=30`**（3 MB 快照优先 + PG 回退 + ClickHouse 历史曲线 + `SCORE_DISCLAIMER`）与 **`POST /api/v1/scores/batch`**（最多 200 标的，快照优先 + 单次 PG `ANY` 回退 + `SCORE_DISCLAIMER`）；旧 AI 前缀评分路由与 `biz-service` 重复评分端点已移除（见 ADR-052）；
  3. **透明可调与零诱导约束**：默认等权 `25/25/25/25`，前端支持用户自定义四维权重实时重算综合分并展开全部子因子分位；全部 API 响应与 UI 卡片固定携带客观免责声明，禁止输出任何收益预测或倾向性操作指引。
- **代价/约束**：消息面依赖规则分类统计，复杂语义理解暂不引入 LLM 打分；盘中不实时重算四维分位，仅按日频批处理更新。

---

## ADR-051：4 位零填充 `0001_` 迁移命名规范与十进制严格排序执行

- **状态**：已采纳并落地（2026-12-29）
- **背景**：早期迁移文件沿用 `V1__init.sql`（Flyway 风格命名），与 `scripts/migrate/apply.sh`（纯 `psql` / HTTP ClickHouse）工具链无关，且存在两位/一位数字混用时的字典序排序隐患（如 `V10__` 排在 `V2__` 之前）。
- **决策**：
  1. 统一全部迁移基线采用 **4 位零填充十进制前缀 + 下划线**：
     - PostgreSQL：`migrations/postgres/0001_init.sql`
     - ClickHouse：`migrations/clickhouse/0001_init.sql`（含 90 天 TTL 的 `alert_event_detail` 归档表；原独立 Doris 迁移目录已随 ADR-052 移除）
  2. 后续增量迁移严格按 `0002_<desc>.sql`、`0003_<desc>.sql` 递增；`scripts/migrate/apply.sh` 与 `scripts/migrate/verify_migrations.py` 基于 4 位前缀按 base-10 严格校验并按序执行，配合 advisory lock 与 SHA-256 checksum 防篡改。
  3. 全仓文档、Makefile 与脚本禁止继续引用旧 `V1__` 路径。
- **代价/约束**：仓库尚处于绿地基线阶段、无存量迁移历史表冲突，直接一次性收敛为 `0001_`；若未来接入已执行过 `V1__` 的历史环境，须先手工对齐 `schema_migrations` 记录后再运行新脚本。

---

## ADR-052：Lean v1.0.0 精简服务拓扑（Go 7→4、去 Doris、统一评分接口）

- **状态**：已采纳并落地（2026-12-29；取代 ADR-002/003/009/016/026 中关于独立进程与常驻 Doris 的部署形态）
- **背景**：v1.0.0 早期拆分的 7 个 Go 小服务（`hq-gateway`、`quote-push`、`ingest-worker`、`ws-gateway`、`notify`、`outbox-publisher`、`rum-collector`）与常驻 Apache Doris 归档层在单机/中小规模部署时引入了过多的镜像、探针、运维配置和内存开销；同时四维客观评分同时存在于 `biz-service` 与 `ai-query`，存在双份实现与契约歧义。
- **决策**：
  1. **Go 服务矩阵由 7 个收敛为 4 个**：
     - `services/hq-gateway`（`:23021`，`ns-realtime`）：保留多源行情接入，并入前端 RUM 上报端点 `POST /api/v1/rum`（SLRU+TTL 按 IP 限流与 `rum_*` 指标）；
     - `services/market-worker`（`:23022`，`ns-realtime`）：合并原 `quote-push`（Redis `snap:*` / 64 槽 `ws_push` 扇出）与 `ingest-worker`（ClickHouse `tick_local` / `kline_local` / `alert_event_detail` 批量入库），并承载可插拔实时计算引擎（见 ADR-053）；
     - `services/ws-gateway`（`:23024`，`ns-push`）：独立保留以支撑 10w~1M WebSocket 长连接弹性扩缩容；
     - `services/notify`（`:23023`，`ns-push`）：合并原 `outbox-publisher` 为内置 Outbox 中继（`FOR UPDATE SKIP LOCKED` 认领与发布，`USER_DATA_DELETE` 进程内处理，零额外 HTTP 跳数）；
  2. **移除 Apache Doris 活跃部署与原独立 Doris 迁移目录**：将 90 天保留期的 `alert_event_detail` 归档表迁入 `migrations/clickhouse/0001_init.sql`（`ReplacingMergeTree(ingest_version)`，按月分区 + `90 DAY DELETE` TTL）；未来若确需跨多维表 BI 分析，可在外部按需部署 Doris 并通过 ClickHouse / PostgreSQL External Catalogs 零侵入挂载，不再于主仓库维护 Doris 迁移与运行时；
  3. **统一单一评分 API 至 `services/ai-query`**：收敛为 `GET /api/v1/scores/{market}/{symbol}?days=30` 与 `POST /api/v1/scores/batch`（最多 200 标的），默认优先读取 3 MB 进程内快照，未命中回退 PG `symbol_score_latest`，单查叠加 ClickHouse `stock_daily_score` 历史曲线，全部响应固定附带 `SCORE_DISCLAIMER`；彻底删除旧 AI 前缀评分路由与 `biz-service` 重复评分接口；
  4. **发布矩阵同步瘦身**：不可变发布镜像由 14 个收敛为 **11 个**（8 份生产 Dockerfile 继续全量钉不可变 `@sha256:` digest）。
- **代价/约束**：`market-worker` 同时承载推送与批量落库（通过 `MARKET_WORKER_ENABLE_PUSH` / `MARKET_WORKER_ENABLE_INGEST` / `MARKET_WORKER_ENABLE_ALERT_ARCHIVE` 开关保持独立启停能力，高负载生产环境仍可按角色拆分 Deployment 副本）；`quote_push_*` 与 `ingest_*` Prometheus 指标名原样保留以兼容现有监控面板与告警规则。

---

## ADR-053：可插拔实时计算引擎（`MARKET_WORKER_COMPUTE_MODE=go|flink`）

- **状态**：已采纳并落地（2026-12-29）
- **背景**：中小规模与本地桌面开发（Compose、`dev-desktop`）场景下，启动 Apache Flink JobManager/TaskManager + RocksDB 集群的资源门槛偏高；而大规模生产场景（`staging`/`prod`、高规则量与 100K tick/s 吞吐）仍需要 Flink `2.3.1` 的分布式状态恢复、Checkpoint/Savepoint 与水平扩容能力。
- **决策**：
  1. 在 `services/market-worker/internal/engine/` 实现轻量级 **Go 实时规则匹配与 1m K 线聚合引擎**，通过环境变量 `MARKET_WORKER_COMPUTE_MODE=go|flink` 在启动期切换（`flink` 为代码默认缺省值，Compose 与 `dev-desktop` overlay 显式设为 `go`，`staging`/`prod` 保持 `flink`）；
  2. **冻结契约与单一事实源共享**：Go 引擎与 Java `rule-core`/Flink 消费完全相同的 Kafka Topic 与 Protobuf 消息（`tick_raw`、`rule_bcast`、`alert_event`、`snapshot_kline`），并共同通过 `proto/fixtures/conditions/{valid,invalid}_rule.json` 跨语言条件夹具测试，确保规则解析、边界判定、`once`/`expire_at`/`session`、`SPIKE` 滑动窗口与 1m K 线差值聚合语义严格一致；
  3. **零停机平滑扩容**：从小规模 `go` 模式升级至大规模 `flink` 模式时，只需拉起 Flink 作业并将 `MARKET_WORKER_COMPUTE_MODE` 切为 `flink`，业务服务、Kafka 契约、前端与下游 `notify`/`ws-gateway` 零改动。
- **代价/约束**：`go` 模式面向单机与轻量部署，不提供 RocksDB 跨节点状态分片与 Savepoint 回滚；当规则量、tick 速率或高可用状态恢复要求超出单实例能力时，必须切换至 `flink` 模式运行。

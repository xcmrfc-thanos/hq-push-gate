# ADR 续篇：v1.0.0 性能架构、客观评分与迁移规范（ADR-049 ~ ADR-051）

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
  2. **双存储分层落地**：历史曲线写入 ClickHouse `stock_daily_score`（3 年 TTL，按 `(market, toYYYYMM(date))` 分区）；最新快照写入 PostgreSQL `symbol_score_latest`（支撑全市场榜单排序、`GET /api/v1/scores/{market}/{symbol}`、`POST /api/v1/scores/batch` 与 `GET /api/v1/ai/scores/{market}/{symbol}?days=30`）；
  3. **透明可调与零诱导约束**：默认等权 `25/25/25/25`，前端支持用户自定义四维权重实时重算综合分并展开全部子因子分位；全部 API 响应与 UI 卡片固定携带客观免责声明，禁止输出任何收益预测或倾向性操作指引。
- **代价/约束**：消息面依赖规则分类统计，复杂语义理解暂不引入 LLM 打分；盘中不实时重算四维分位，仅按日频批处理更新。

---

## ADR-051：4 位零填充 `0001_` 迁移命名规范与十进制严格排序执行

- **状态**：已采纳并落地（2026-12-29）
- **背景**：早期迁移文件沿用 `V1__init.sql`（Flyway 风格命名），与 `scripts/migrate/apply.sh`（纯 `psql` / HTTP ClickHouse）工具链无关，且存在两位/一位数字混用时的字典序排序隐患（如 `V10__` 排在 `V2__` 之前）。
- **决策**：
  1. 统一全部迁移基线采用 **4 位零填充十进制前缀 + 下划线**：
     - PostgreSQL：`migrations/postgres/0001_init.sql`
     - ClickHouse：`migrations/clickhouse/0001_init.sql`
     - Doris（可选归档）：`migrations/doris/0001_alert_event_detail.sql`
  2. 后续增量迁移严格按 `0002_<desc>.sql`、`0003_<desc>.sql` 递增；`scripts/migrate/apply.sh` 与 `scripts/migrate/verify_migrations.py` 基于 4 位前缀按 base-10 严格校验并按序执行，配合 advisory lock 与 SHA-256 checksum 防篡改。
  3. 全仓文档、Makefile 与脚本禁止继续引用旧 `V1__` 路径。
- **代价/约束**：仓库尚处于绿地基线阶段、无存量迁移历史表冲突，直接一次性收敛为 `0001_`；若未来接入已执行过 `V1__` 的历史环境，须先手工对齐 `schema_migrations` 记录后再运行新脚本。

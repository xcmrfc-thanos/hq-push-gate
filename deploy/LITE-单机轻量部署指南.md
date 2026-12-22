# 单机轻量部署指南（2C4G 云服务器 / 极简模式）

> 适用场景：小内存云主机（2C4G 起）或个人小团队，**不需要百万 WS 连接与 Flink 集群**，低成本稳定跑通 **AIQuery 对话式选股 + 策略雷达动态选股池 + 多端点 Hooks（Webhook / 飞书 / 钉钉 / 企微）**。本地电脑内存紧张时无需本机起容器，直接部署到云主机即可。

## 1. 架构对比与资源占用

| 组件 | 完整分布式版（`docker-compose.yml`） | 单机轻量版（`docker-compose.lite.yml`） |
|---|---|---|
| PostgreSQL 18 | ✅ | ✅（内存限额 `192MB`） |
| Redis 8 | ✅ | ✅（内存限额 `64MB`，`maxmemory 48mb`） |
| ClickHouse 26.3 | ✅ | ✅（内存限额 `512MB` + `deploy/clickhouse/lite-config.xml` 低内存配置） |
| Kafka 4.1 + Flink 1.20 | ✅（~3GB+ 内存） | ❌ 关闭（策略雷达直接扫描 CK + PG） |
| APISIX / Doris / Grafana | 按 profile 开启 | ❌ 关闭 |
| 需启动的业务进程 | 9 个服务 | **仅需 3 个**：`ai-query` + `biz-service`（`-Xmx384m`）+ 静态前端 |
| 三件套容器上限 | 4GB ~ 8GB+ | **768 MB**（含业务进程约 1.3~1.6 GB，2C4G 云主机可稳跑） |

> **Lite 模式无 Kafka / `ingest-worker`**：实时 Tick / 1m K 线写入链路已关闭，选股宽表不再由实时流驱动，
> 而是由下方「元数据同步 + 日频指标计算」两条离线命令（或交易日 Crontab）驱动。
> ClickHouse 低内存配置已通过 `deploy/clickhouse/lite-config.xml` 挂载到 `/etc/clickhouse-server/config.d/lite.xml`，
> 将内存占比限制为 60%、后台合并线程降至 2、并发查询上限 16、mark cache 64MB，避免 512MB 容器 OOM。

## 2. 一键启动步骤

```bash
# 1. 启动三件套基础设施（PG 18 + Redis 8 + ClickHouse 26.3；端口仅绑定 127.0.0.1）
make up-lite

# 2. 应用数据库增量迁移与 SHA-256 校验（首启后如新增 V2+ 迁移可执行）
PGPASSWORD=hqpush CH_PASSWORD=hqpush bash scripts/migrate/apply.sh --target all

# 3. 离线快照/元数据：回填全市场股票元数据到 PostgreSQL symbol_meta
#    （含板块/行业/概念题材/主力资金净流入/PE/PB/ROE/换手率；依赖 psycopg + httpx）
HQ_PG_HOST=127.0.0.1 HQ_PG_PORT=23001 HQ_PG_PASSWORD=hqpush python3 scripts/backfill/sync_symbol_meta.py

# 4. 离线日频指标：计算收盘技术指标宽表写入 ClickHouse stock_daily_indicator
#    （MA/MACD/RSI/20日与60日新高/连涨；依赖已有 stock_daily 日线数据）
#    若仅有 kline_local 1m K 线，可追加 --rollup-kline 先从 1m 聚合补齐 stock_daily
HQ_CLICKHOUSE_URL=http://127.0.0.1:23004 HQ_CLICKHOUSE_PASSWORD=hqpush \
  python3 scripts/daily/compute_daily_indicators.py --days 3

# 5. 启动 AI 选股引擎（端口 23041）
cd services/ai-query && HQ_PG_HOST=127.0.0.1 HQ_PG_PASSWORD=hqpush python3 -m uvicorn app.main:app --host 127.0.0.1 --port 23041

# 6. 启动业务与策略雷达服务（端口 23026）
cd services/biz-service && mvn spring-boot:run

# 7. 启动前端工作台（PC: 23031 / H5: 23032）
make web-dev-pc
```

## 3. 收盘定时任务建议（Crontab）

Lite 模式关闭 Kafka / `ingest-worker` 后，没有实时流写入 `symbol_meta` 与 `stock_daily_indicator`，
选股宽表完全依赖以下两条离线同步命令（本地/云主机均可执行，K8s 中对应
`deploy/k8s/30-jobs/sync-symbol-meta.yaml` 与 `compute-daily-indicators.yaml` 两个 CronJob）：

- **元数据/快照同步**：`python3 scripts/backfill/sync_symbol_meta.py` 将东财全市场快照写入 PG `symbol_meta`；
- **日频指标计算**：`python3 scripts/daily/compute_daily_indicators.py --days 2` 读取 CK `stock_daily` 计算并写入
  `stock_daily_indicator`；如 CK 中仅有 `kline_local` 1m 数据可加 `--rollup-kline` 先聚合日线。

在 4C8G 云服务器上，配置两条交易日盘后 Cron 即可保持选股宽表每日自动更新：

```cron
# 交易日 15:10 同步全市场基本面 + 资金流 + 概念题材到 PostgreSQL 18
10 15 * * 1-5 cd /opt/hq-push-gate && HQ_PG_PASSWORD=... python3 scripts/backfill/sync_symbol_meta.py >> /var/log/hq-sync-meta.log 2>&1

# 交易日 15:25 计算日频技术指标宽表写入 ClickHouse stock_daily_indicator
25 15 * * 1-5 cd /opt/hq-push-gate && HQ_CLICKHOUSE_PASSWORD=... python3 scripts/daily/compute_daily_indicators.py --days 2 >> /var/log/hq-indicators.log 2>&1
```

## 4. 何时切回完整分布式版？

当你未来需要：
- **秒级实时 Tick 价格预警 / K 线实时推送**（需启用 `hq-gateway` + `Kafka` + `Flink` + `quote-push` + `ws-gateway` + `notify`）；
- **高并发长连接与多节点容灾**（切换 `deploy/k8s/`）。

底层 PostgreSQL 18、Redis 8、ClickHouse Schema 与接口契约**100% 同源无切换成本**，随时可平滑升级。

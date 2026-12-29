# 单机轻量部署指南（2C4G / 4C8G 云服务器）

> 适用场景：小内存云主机或个人团队，**不需要百万 WS 连接与 Flink 集群**，低成本稳定跑通 **AIQuery 对话式选股 + 策略雷达动态选股池 + 多端点 Hooks（Webhook / 飞书 / 钉钉 / 企微）**。

## 1. 架构对比与资源占用

| 组件 | 完整分布式版（`deploy/docker-compose.yml`） | 单机轻量版（`deploy/docker-compose.lite.yml`） |
|---|---|---|
| PostgreSQL `18` | ✅ | ✅（内存限额 `192MB`，`max_connections=60`、`shared_buffers=64MB`、`work_mem=2MB`） |
| Redis `8.2` | ✅ | ✅（内存限额 `64MB`，`maxmemory 48mb`） |
| ClickHouse `26.8` | ✅ | ✅（内存限额 `512MB` + `deploy/clickhouse/lite-config.xml` 低内存配置） |
| Kafka `4.4.0` + Flink `2.3.1` | ✅（~3GB+ 内存） | ❌ 关闭（策略雷达直接扫描 CK + PG） |
| APISIX `3.21` / 监控栈 | 按 profile 开启 | ❌ 关闭 |
| 需启动的业务进程 | 6 个核心后端服务（4 Go + `biz-service` + `ai-query`）+ 可选 Flink + Web | **仅需 3 个**：`ai-query` + `biz-service`（`-Xmx384m`）+ 静态前端 |
| 三件套容器上限 | 4GB ~ 8GB+ | **768 MB**（含业务进程约 1.3~1.6 GB，2C4G 云主机可稳跑） |

> **Lite 模式无 Kafka / `market-worker`**：实时 Tick / 1m K 线写入链路已关闭，选股宽表由下方「元数据同步 + 日频指标计算」离线命令（或交易日 Crontab）驱动。
> `deploy/clickhouse/lite-config.xml` 将 ClickHouse 内存占比限制为 60%、后台合并线程降至 2、并发查询上限 16、mark cache 64MB，避免 512MB 容器 OOM。
> `ai-query` 的 OTLP/HTTP 导出器为**可选配置**：未设置 `OTEL_EXPORTER_OTLP_ENDPOINT` 时不启动导出，仅保留结构化 JSON 日志与 W3C `traceparent` 透传。

## 2. 一键启动步骤

```bash
# 0. 初始化本地环境变量（生产须替换为随机密钥）
cp .env.example .env && set -a && source .env && set +a

# 1. 启动三件套基础设施（PG 18 + Redis 8.2 + ClickHouse 26.8；端口仅绑定 127.0.0.1）
make up-lite

# 2. 应用数据库基线与校验（migrations/postgres/0001_init.sql + migrations/clickhouse/0001_init.sql）
python3 scripts/migrate/verify_migrations.py
PGPASSWORD=hqpush CH_PASSWORD=hqpush bash scripts/migrate/apply.sh --target all

# 3. 离线快照/元数据：回填全市场股票元数据到 PostgreSQL symbol_meta
HQ_PG_HOST=127.0.0.1 HQ_PG_PORT=23001 HQ_PG_PASSWORD=hqpush python3 scripts/backfill/sync_symbol_meta.py

# 4. 离线日频指标：计算收盘技术指标宽表写入 ClickHouse stock_daily_indicator
#    若仅有 kline_local 1m K 线，可追加 --rollup-kline 先聚合日线
HQ_CLICKHOUSE_URL=http://127.0.0.1:23004 HQ_CLICKHOUSE_PASSWORD=hqpush \
  python3 scripts/daily/compute_daily_indicators.py --days 3

# 5. 安装共享规则核心并启动业务与策略雷达服务（端口 23026）
(cd services/rule-core && mvn -q -DskipTests install)
(cd services/biz-service && mvn spring-boot:run)

# 6. 启动 AI 选股引擎（端口 23041；OTLP 导出可选）
(cd services/ai-query && HQ_PG_HOST=127.0.0.1 HQ_PG_PASSWORD=hqpush python3 -m uvicorn app.main:app --host 127.0.0.1 --port 23041)

# 7. 安装依赖并启动前端工作台（PC: 23031 / H5: 23032）
make web-install && make web-dev-pc

# 8. 可选：同步公告与计算 4 维客观评分，并运行 Lite 端到端冒烟
HQ_PG_HOST=127.0.0.1 HQ_PG_PORT=23001 HQ_PG_PASSWORD=hqpush python3 scripts/daily/sync_announcements.py --days 7
HQ_PG_HOST=127.0.0.1 HQ_PG_PORT=23001 HQ_PG_PASSWORD=hqpush HQ_CLICKHOUSE_URL=http://127.0.0.1:23004 HQ_CLICKHOUSE_PASSWORD=hqpush \
  python3 scripts/daily/compute_daily_scores.py --batch-size 250
python3 scripts/ops/smoke_e2e.py --mode lite
```

## 3. 收盘定时任务建议（Crontab）

在云主机上配置交易日盘后 Cron 即可保持选股宽表与 4 维评分每日自动更新（K8s 中对应 `deploy/k8s/30-jobs/` 的 `sync-symbol-meta`、`compute-daily-indicators`、`sync-announcements` 与 `compute-daily-scores`）：

```cron
# 交易日 15:10 同步全市场基本面 + 资金流 + 概念题材到 PostgreSQL 18
10 15 * * 1-5 cd /opt/hq-push-gate && HQ_PG_PASSWORD=... python3 scripts/backfill/sync_symbol_meta.py >> /var/log/hq-sync-meta.log 2>&1

# 交易日 15:25 计算日频技术指标宽表写入 ClickHouse stock_daily_indicator
25 15 * * 1-5 cd /opt/hq-push-gate && HQ_CLICKHOUSE_PASSWORD=... python3 scripts/daily/compute_daily_indicators.py --days 2 >> /var/log/hq-indicators.log 2>&1

# 交易日 17:45 同步公开公告元数据写入 PostgreSQL symbol_event_daily
45 17 * * 1-5 cd /opt/hq-push-gate && HQ_PG_PASSWORD=... python3 scripts/daily/sync_announcements.py --days 7 >> /var/log/hq-announcements.log 2>&1

# 交易日 18:00 计算 4 维客观评分写入 CK stock_daily_score 与 PG symbol_score_latest
0 18 * * 1-5 cd /opt/hq-push-gate && HQ_PG_PASSWORD=... HQ_CLICKHOUSE_PASSWORD=... python3 scripts/daily/compute_daily_scores.py --batch-size 250 >> /var/log/hq-scores.log 2>&1
```

## 4. 升级至完整分布式版

当需要秒级实时 Tick 预警 / 实时 K 线推送（启用 `hq-gateway` + `Kafka 4.4.0` + `market-worker`（默认 `MARKET_WORKER_COMPUTE_MODE=go`，按需叠加 `Flink 2.3.1` 引擎）+ `ws-gateway` + `notify`）或高并发多节点容灾（切换 `deploy/k8s/`）时，底层 PostgreSQL `18`、Redis `8.2`、ClickHouse `26.8` Schema 与接口契约 **100% 同源无切换成本**。

# 单机轻量部署指南（2C4G 云服务器 / 极简模式）

> 适用场景：小内存云主机（2C4G 起）或个人小团队，**不需要百万 WS 连接与 Flink 集群**，低成本稳定跑通 **AIQuery 对话式选股 + 策略雷达动态选股池 + 多端点 Hooks（Webhook / 飞书 / 钉钉 / 企微）**。本地电脑内存紧张时无需本机起容器，直接部署到云主机即可。

## 1. 架构对比与资源占用

| 组件 | 完整分布式版（`docker-compose.yml`） | 单机轻量版（`docker-compose.lite.yml`） |
|---|---|---|
| PostgreSQL 18 | ✅ | ✅（内存限额 `192MB`） |
| Redis 8 | ✅ | ✅（内存限额 `64MB`，`maxmemory 48mb`） |
| ClickHouse 26.3 | ✅ | ✅（内存限额 `512MB`） |
| Kafka 4.1 + Flink 1.20 | ✅（~3GB+ 内存） | ❌ 关闭（策略雷达直接扫描 CK + PG） |
| APISIX / Doris / Grafana | 按 profile 开启 | ❌ 关闭 |
| 需启动的业务进程 | 9 个服务 | **仅需 3 个**：`ai-query` + `biz-service`（`-Xmx384m`）+ 静态前端 |
| 三件套容器上限 | 4GB ~ 8GB+ | **768 MB**（含业务进程约 1.3~1.6 GB，2C4G 云主机可稳跑） |

## 2. 一键启动步骤

```bash
# 1. 启动三件套基础设施（PG 18 + Redis 8 + ClickHouse 26.3）
make up-lite

# 2. 应用数据库增量迁移与 SHA-256 校验（首启后如新增 V2+ 迁移可执行）
PGPASSWORD=hqpush CH_PASSWORD=hqpush bash scripts/migrate/apply.sh --target all

# 3. 回填全市场股票元数据（含板块/行业/概念题材/主力资金净流入/PE/PB/ROE/换手率）
HQ_PG_PASSWORD=hqpush python3 scripts/backfill/sync_symbol_meta.py

# 4. 补齐日线并计算收盘技术指标宽表（MA/MACD/RSI/20日与60日新高/连涨）
HQ_CLICKHOUSE_PASSWORD=hqpush python3 scripts/daily/compute_daily_indicators.py --days 3

# 5. 启动 AI 选股引擎（端口 23041）
cd ai-query && HQ_PG_HOST=127.0.0.1 HQ_PG_PASSWORD=hqpush python3 -m uvicorn app.main:app --host 127.0.0.1 --port 23041

# 6. 启动业务与策略雷达服务（端口 23026）
cd services/biz-service && mvn spring-boot:run

# 7. 启动前端工作台（PC: 23031 / H5: 23032）
make web-dev-pc
```

## 3. 收盘定时任务建议（Crontab）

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

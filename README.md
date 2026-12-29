<div align="center">

<p align="center">
  <img src="docs/assets/banner.apng" width="960" alt="hq-push-gate 智析平台"/>
</p>

# 智析平台 · hq-push-gate

**AI 智能选股（AIQuery） · 实时行情扇出 · 策略雷达与多端点 Hooks 秒级推送**

[![Version](https://img.shields.io/badge/Version-v1.0.0-0F766E?style=for-the-badge)](CHANGELOG.md)
[![Go](https://img.shields.io/badge/Go-1.27.4-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev)
[![Java](https://img.shields.io/badge/Java_21-Spring_Boot_4.1.4_%7C_Flink_2.3.1-E6526F?style=for-the-badge&logo=apacheflink&logoColor=white)](https://flink.apache.org)
[![Python](https://img.shields.io/badge/Python-3.13_FastAPI-3776AB?style=for-the-badge&logo=python&logoColor=white)](https://fastapi.tiangolo.com)
[![React](https://img.shields.io/badge/React-19_Node_24-61DAFB?style=for-the-badge&logo=react&logoColor=black)](https://react.dev)
[![Kafka](https://img.shields.io/badge/Kafka-4.4_KRaft-231F20?style=for-the-badge&logo=apachekafka&logoColor=white)](https://kafka.apache.org)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-18-4169E1?style=for-the-badge&logo=postgresql&logoColor=white)](https://www.postgresql.org)
[![ClickHouse](https://img.shields.io/badge/ClickHouse-26.8_LTS-FFCC01?style=for-the-badge&logo=clickhouse&logoColor=black)](https://clickhouse.com)
[![Redis](https://img.shields.io/badge/Redis-8.2-DC382D?style=for-the-badge&logo=redis&logoColor=white)](https://redis.io)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue?style=for-the-badge&logo=apache&logoColor=white)](LICENSE)

`≥ 100K tick/s` · `预警 P99 < 2s` · `WS 百万连接架构` · `多轮 AI 选股` · `多端点 Hooks 推送` · `W3C OTel 追踪`

**[文档导航](docs/README.md)** ｜ **[快速启动教程](docs/ops/deploy/quickstart-tutorial.md)** ｜ **[中间件指南](docs/ops/deploy/middleware-guide.md)** ｜ **[AI 选股与 Hooks](docs/product/01-ai-screener-and-hooks.md)** ｜ **[系统架构](docs/architecture/02-system-architecture.md)** ｜ **[ADR 记录](docs/architecture/07-adr.md)** ｜ **[变更日志](CHANGELOG.md)**

</div>

---

## 核心能力

- **🤖 AI 智能选股与四维客观评分（`services/ai-query`）**：**~3 MB 进程内全市场快照**（2s Redis 热刷 + 5m/事件 PG/CK 温刷）与 **L0 确定性解析器**（`fast_parser.py`），免引入 ES 等重型检索引擎；多渠道 LLM 网关（加权轮询 + 熔断故障转移 + 原子日配额）；支持 20 类白名单条件、16 种排序、14 项过滤、15m 频次预览缓存、多轮对话追问缓存与异步 `FewshotRepo` 飞轮；统一承载纯统计、零 LLM 的日频四维客观评分接口（`GET /api/v1/scores/{market}/{symbol}?days=30` 与 `POST /api/v1/scores/batch`，快照优先 + PG 回退 + `SCORE_DISCLAIMER`）。
- **🪝 策略雷达与多端点 Hooks（`services/biz-service` + `services/rule-core` + `services/notify`）**：实时个股规则与全市场动态选股池雷达共享纯 Java `hq-rule-core`（`services/rule-core`）规则校验与交易日历；出站 HTTP 统一采用 JDK `21` `HttpClient`；`notify` 内置 Outbox 中继（`USER_DATA_DELETE` 进程内处理），支持自定义多端点（HMAC v2 Webhook / 飞书 / 钉钉 / 企业微信 / 邮件 / 短信）、**12 个统一模板变量**（`event_type`、`market`、`trigger_time`、`symbol`、`name`、`price`、`pct`、`title`、`detail`、`radar_name`、`count`、`symbols_text`）、DND 静默时段、突发聚合窗口、端点健康度自动降级/恢复、72h `alert-inbox` 可靠投递与 ACK 补拉、跨语言 `SecretBox`（AES-256-GCM）加密与 IPv4/IPv6 全链路 SSRF 防护。
- **⚡ 流式计算与海量实时推送（`services/hq-gateway` + `services/market-worker` + `services/flink` + `services/ws-gateway`）**：精简 **4 个 Go 服务**矩阵——`hq-gateway`（`:23021`）整合多源 `FailoverSource` 故障转移与 `POST /api/v1/rum`（SLRU+TTL 限流、`rum_*` 指标）；`market-worker`（`:23022`）整合 200ms 合并刷 Redis `8.2` 快照、64 槽位 `ws_push` 扇出、ClickHouse 批量入库（含 90 天 `alert_event_detail`）与**可插拔实时规则/1m K 线计算引擎**（`MARKET_WORKER_COMPUTE_MODE=go|flink`，与 Java `rule-core`/Flink 共享 `proto/fixtures/conditions/{valid,invalid}_rule.json` 夹具；Compose/`dev-desktop` 默认 `go`，`staging`/`prod` 默认 `flink`）；`flink`（`2.3.1`）以 `KeyedCoProcessFunction` + `ProtoTypeSerializer` + `rule_bcast` 日志压缩支撑大规模计算；`ws-gateway`（`:23024`）提供 64 分片 Hub、一次性 `POST /api/v1/auth/ws-ticket`、权益差频回源与租约 fencing 校验；K8s Redis 拓扑采用 `RedisReplication` + `RedisSentinel`。

---

## 实时主链路 · Hot Path

<p align="center">
  <img src="docs/assets/pipeline.apng" width="960" alt="实时主链路 · HOT PATH"/>
</p>

## 系统总体架构 · v1.0.0

<p align="center">
  <img src="docs/assets/architecture.apng" width="960" alt="HQ-PUSH-GATE 系统总体架构"/>
</p>

<details>
<summary>展开四条主链路速查（纯文本，终端可读）</summary>

```text
1. 实时行情扇出：东财/sim → hq-gateway(FailoverSource + RUM) → Kafka(tick_raw) → market-worker(200ms合并 + CK批量入库) → Redis 8.2 + ws_push(64槽) → ws-gateway → PC/H5
2. 规则预警闭环：biz-service(rule-core) → PG 18(Outbox) → notify(内置Outbox中继) → Kafka(rule_bcast compact) → market-worker(go) / Flink 2.3.1(flink) → alert_event → notify(alert-inbox 72h) → ws-gateway / 多端点 Hooks
3. AI 选股与雷达：PC/H5 → APISIX 3.21(JWT+可信X-User-Id) → ai-query(Python 3.13 + 3MB快照 + 统一 /api/v1/scores/*) → ClickHouse 26.8 宽表 + PG 18 → 策略雷达(biz-service) → notify 多端点 Hooks
4. 全链路可观测：Go(含 hq-gateway /api/v1/rum) / Java / Python(OTLP/HTTP) / Flink → W3C traceparent → OTel Collector → Tempo + Prometheus + Loki + Alloy + Grafana
```

</details>

---

## 快速开始

### 前置依赖
Go `1.27.4` · JDK `21`（`rule-core`、`biz-service`、`flink` 统一 Java 21 LTS）· Node `24.x` · Python `3.13` · Docker Compose

首先可参考仓库根目录环境变量模板 `.env.example` 配置本地开发参数（不含任何真实凭据）。

### 模式一：4C8G 单机轻量模式（专注 AI 选股 + 策略雷达 + 多端点 Hooks）
```bash
make up-lite                     # 仅启 PostgreSQL 18 + Redis 8.2 + ClickHouse 26.8
make migrate-all                 # 应用绿地基线迁移（PG/CK 0001_init.sql）
make sync-meta                   # 同步全市场标的元数据与基本面
make run-ai-query                # 启动 ai-query (23041)
make web-dev-pc                  # 启动 PC 前端 (23031)
```
详见 [docs/ops/deploy/lite.md](docs/ops/deploy/lite.md) 与分步入门教程 [docs/ops/deploy/quickstart-tutorial.md](docs/ops/deploy/quickstart-tutorial.md)（中间件排障与命令速查见 [docs/ops/deploy/middleware-guide.md](docs/ops/deploy/middleware-guide.md)）。

### 模式二：完整实时行情与预警链路
```bash
make up                          # 启动 PG 18 / Redis 8.2 / Kafka 4.4 / ClickHouse 26.8
make migrate-all
make run-hq-gateway              # 23021（含 POST /api/v1/rum；可配 HQ_GATEWAY_SOURCE=sim 或 eastmoney）
make run-market-worker           # 23022（默认 MARKET_WORKER_COMPUTE_MODE=go；可选 flink）
make run-notify                  # 23023（内置 Outbox 中继 + 多端点 Hooks）
make run-ws-gateway              # 23024
(cd services/rule-core && mvn -q -DskipTests install)
(cd services/biz-service && mvn spring-boot:run)   # 23026
make web-install && make web-dev-pc                # 23031
```
Flink 作业构建提交、K 线回填、APISIX 边缘网关与观测栈启动见 [docs/ops/README.md](docs/ops/README.md)。

### 本地门禁与供应链安全验证
```bash
make check                                         # proto/gofmt/go.mod/迁移/文档断链/Go vet & test
(cd services/rule-core && mvn -q test)             # 共享规则核心单测
(cd services/biz-service && mvn -q test)           # Java 业务服务单测
(cd services/flink && mvn -q test)                 # Flink 流计算算子单测
python3 -m pytest services/ai-query/app/tests -q   # Python AI 查询测试
make web-check && (cd web && npm run build)        # Biome + tsc + Vitest + 三端构建
make audit && bash scripts/security/verify-pins.sh # 四栈漏洞审计 + 8 份 Dockerfile digest 校验
```

---

## 仓库目录结构

| 目录 | 说明 |
|---|---|
| `services/` | 全部后端服务与流计算：`ai-query`（Python，含统一 `/api/v1/scores/*`）、`rule-core` / `biz-service` / `flink`（Java）、**4 个 Go 服务** `hq-gateway`（含 RUM）/ `market-worker`（推送+CK入库+可插拔计算引擎）/ `ws-gateway` / `notify`（含 Outbox 中继） |
| `packages/` | 纯 Go 共享基础包（`contract`、`kafkax`、`secretx`、`obs`、`resilience`、`httpx`、`configx`、`featureflags`） |
| `web/` | 前端独立 Monorepo（`apps/{pc-web,h5,admin}` + `packages/{shared,api-client,web-core}`），详见 [web/README.md](web/README.md) |
| `proto/` | 公共 Protobuf 消息契约、`buf*.yaml` 及 4 份跨语言条件夹具（`proto/fixtures/conditions/{valid_rule,invalid_rule,valid_query,invalid_query}.json`） |
| `migrations/` | 绿地基线迁移（4 位零填充命名）：`migrations/postgres/0001_init.sql`（PG 18、`pg_trgm`、20 张表/UUIDv7）、`migrations/clickhouse/0001_init.sql`（minmax 跳数索引、`stock_daily_score`、90 天 `alert_event_detail` 归档表） |
| `deploy/` | 全部部署与基础设施：`docker/`、`docker-compose*.yml`、`apisix/`、`k8s/`（[README](deploy/k8s/README.md)）、`observability/`、`terraform/`（[README](deploy/terraform/README.md)）、`status-page/` |
| `scripts/` | 运维、回填、日频指标、对账、迁移、备份恢复、供应链与安全检查、文档断链校验、动效渲染、压测与脚本回归测试（`scripts/tests/`） |
| `docs/` | 三大活跃文档域（`architecture/`、`product/`、`ops/`）与动效资源（`assets/`），总入口见 [docs/README.md](docs/README.md) |

---

## 免责声明与许可证

- **业务边界**：仅提供行情展示、技术指标计算、条件预警、AI 条件筛选与消息触达；**不做实盘交易、投资建议或资金托管**，所有输出均**不构成投资建议**。
- **许可证**：本项目基于 [Apache-2.0](LICENSE) 协议开源，行情数据来自公开免费接口与内置模拟源。

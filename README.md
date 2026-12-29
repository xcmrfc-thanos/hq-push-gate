<div align="center">

<p align="center">
  <img src="docs/assets/banner.apng" width="960" alt="hq-push-gate 智析平台"/>
</p>

# 智析平台 · hq-push-gate

**AI 智能选股（AIQuery） · 四维客观评分 · 实时行情扇出 · 策略雷达与多端点 Hooks 秒级推送**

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

`≥ 100K tick/s` · `预警 P99 < 2s` · `WS 百万连接架构` · `~3 MB 内存快照选股` · `多端点 Hooks 推送` · `W3C OTel 追踪`

**[快速启动教程](docs/ops/deploy/quickstart-tutorial.md)** ｜ **[文档导航](docs/README.md)** ｜ **[系统架构](docs/architecture/02-system-architecture.md)** ｜ **[数据契约](docs/architecture/03-data-and-contracts.md)** ｜ **[中间件指南](docs/ops/deploy/middleware-guide.md)** ｜ **[ADR 记录](docs/architecture/07-adr.md)** ｜ **[变更日志](CHANGELOG.md)**

</div>

---

## 核心能力

| 能力域 | 核心组件 | 关键特性 |
|---|---|---|
| **🤖 AI 智能选股与四维评分** | `services/ai-query`（Python `3.13` + FastAPI） | **~3 MB 进程内全市场快照**（2s Redis 热刷 + 5m/事件 PG/CK 温刷）与 **L0 确定性快路径**（免 ES）；20 类白名单条件、16 种排序、14 项过滤、15m 频次预览缓存、多轮对话追问、多渠道 LLM 熔断网关与原子日配额；统一承载零 LLM 日频四维客观评分（`GET /api/v1/scores/{market}/{symbol}?days=30`、`POST /api/v1/scores/batch`，附 `SCORE_DISCLAIMER`） |
| **🪝 策略雷达与多端点 Hooks** | `services/biz-service` + `services/rule-core` + `services/notify` | 实时个股规则与全市场动态选股池雷达共享纯 Java `hq-rule-core`（规则校验与交易日历）；单表 `user_webhook_endpoint` 支持 HMAC v2 Webhook / 飞书 / 钉钉 / 企业微信 / 邮件 / 短信多端点与 **12 个统一模板变量**；DND 静默时段、突发聚合窗口、健康度自动降级/恢复、72h `alert-inbox` 补拉 ACK、`notify` 内置 Outbox 中继（含进程内 `USER_DATA_DELETE`）、AES-256-GCM `SecretBox` 与 IPv4/IPv6 全链路 SSRF 防护 |
| **⚡ 精简 4-Go 实时扇出与计算** | `hq-gateway` · `market-worker` · `ws-gateway` · `Flink 2.3.1` | `hq-gateway`（多源 `FailoverSource` + 内置 `POST /api/v1/rum`）；`market-worker`（200ms 合并刷 Redis 快照、64 槽位 `ws_push` 扇出、ClickHouse 批量入库含 90d `alert_event_detail` 归档，以及**可插拔实时规则/1m K 线计算引擎** `MARKET_WORKER_COMPUTE_MODE=go|flink`，Compose/`dev-desktop` 默认 `go`，`staging`/`prod` 默认 `flink`）；`ws-gateway`（64 分片 Hub、一次性 `tk_` `ws-ticket`、权益差频与租约 fencing） |
| **🔭 可观测与供应链安全** | OTel · Prometheus · Loki · GitHub Actions | 纯 W3C `traceparent` 跨 Go / Java / Python / Flink 透传至 Tempo；Prometheus 4 份告警规则文件 + Grafana/Loki/Alloy；**11 个不可变镜像**发布矩阵、**8 份生产 Dockerfile** 全量钉 SHA-256 digest、Trivy 阻断扫描、CycloneDX SBOM 与 cosign keyless 签名；K8s 加固清单与 Terraform AWS 骨架 |

---

## 实时主链路与系统架构

### 实时主链路 · HOT PATH

<p align="center">
  <img src="docs/assets/pipeline.apng" width="960" alt="实时主链路 · HOT PATH"/>
</p>

### 系统总体架构 · v1.0.0

<p align="center">
  <img src="docs/assets/architecture.apng" width="960" alt="HQ-PUSH-GATE 系统总体架构"/>
</p>

<details>
<summary>展开四条主链路速查（纯文本，终端可读）</summary>

```text
1. 实时行情扇出：东财/sim → hq-gateway(FailoverSource + RUM) → Kafka(tick_raw) → market-worker(200ms合并 + CK批量入库) → Redis 8.2 + ws_push(64槽) → ws-gateway → PC/H5
2. 规则预警闭环：biz-service(rule-core) → PG 18(Outbox) → notify(内置Outbox中继) → Kafka(rule_bcast compact) → market-worker(go) / Flink 2.3.1(flink) → alert_event → notify(alert-inbox 72h) → ws_push / 多端点 Hooks
3. AI 选股与雷达：PC/H5 → APISIX 3.21(JWT+可信X-User-Id) → ai-query(Python 3.13 + 3MB快照 + 统一 /api/v1/scores/*) → ClickHouse 26.8 宽表 + PG 18 → 策略雷达(biz-service) → notify 多端点 Hooks
4. 全链路可观测：Go(含 hq-gateway /api/v1/rum) / Java / Python(OTLP/HTTP) / Flink → W3C traceparent → OTel Collector → Tempo + Prometheus + Loki + Alloy + Grafana
```

</details>

---

## 服务与端口矩阵（`127.0.0.1`）

### 核心业务与前端应用

| 服务 / 应用 | 技术栈 | 宿主机端口 | 职责 |
|---|---|---:|---|
| `hq-gateway` | Go `1.27.4` | `23021` | 多源行情接入（`sim` / `eastmoney`）+ 内置 `POST /api/v1/rum` |
| `market-worker` | Go `1.27.4` | `23022` | 200ms 合并扇出、CK 批量入库（含 90d 告警归档）、可插拔 `go\|flink` 计算引擎 |
| `notify` | Go `1.27.4` | `23023` | `alert-inbox` 72h、多端点 Hooks 投递、内置 Outbox 中继与注销清理 |
| `ws-gateway` | Go `1.27.4` | `23024` | 64 分片 WebSocket Hub、一次性 `ws-ticket`、权益差频、租约 fencing |
| `biz-service` | Java `21` · Spring Boot `4.1.4` | `23026` | 认证、规则、策略雷达、端点管理、商业化配额、隐私导出/注销、OpenAPI |
| `ai-query` | Python `3.13` · FastAPI | `23041` | AI 智能选股、~3 MB 内存快照、LLM 网关、统一 `/api/v1/scores/*` |
| `flink`（可选） | Java `21` · Flink `2.3.1` | `23006` | `MARKET_WORKER_COMPUTE_MODE=flink` 时启用（`--profile flink`） |
| `pc-web` / `h5` / `admin` | React `19` · Vite `8` | `23031` / `23032` / `5175` | PC 工作台 / H5 移动端 / 内网运维台 |

### 基础设施与可观测常用端口

| 组件 | 宿主机端口 | 说明 |
|---|---:|---|
| PostgreSQL `18` / Redis `8.2` / Kafka `4.4` | `23001` / `23002` / `23003` | 默认底座（Lite 模式仅启 PG + Redis + CK） |
| ClickHouse `26.8`（HTTP / Native） | `23004` / `23005` | 时序明细、宽表、四维评分与 90d 告警归档 |
| APISIX `3.21`（HTTP / HTTPS / metrics） | `23010` / `23011` / `23012` | `--profile edge` 启用 |
| Prometheus / Grafana / Alertmanager | `23007` / `23008` / `23009` | `--profile obs` 启用（需非空 `GF_SECURITY_ADMIN_PASSWORD`） |
| OTel（gRPC / HTTP） / Tempo / Loki | `23034` / `23035` / `23036` / `23037` | `--profile obs` 启用 |
| `status-page` | `23040` | `--profile status` 启用 |

完整端口清单与环境变量默认值见 [.env.example](.env.example)。

---

## 快速开始

### 前置依赖与环境初始化

Go `1.27.4` · JDK `21`（`rule-core`、`biz-service`、`flink` 统一 Java 21 LTS）· Maven `3.9+` · Node `24.x` · Python `3.13` · Docker Compose v2

```bash
cp .env.example .env
set -a && source .env && set +a
```

> 本地模板仅含开发占位符；生产环境必须通过 Secret / External Secrets 注入随机密钥（详见 [secrets-rotation.md](docs/ops/security/secrets-rotation.md)）。

### 模式一：2C4G / 4C8G 单机轻量模式（AI 选股 + 四维评分 + 策略雷达 + Hooks）

三件套容器内存上限 **768 MB**（PostgreSQL `192m` + Redis `64m` + ClickHouse `512m`）：

```bash
make up-lite                                        # 启动 PG 18 + Redis 8.2 + ClickHouse 26.8
make migrate-all                                    # 应用 0001_init.sql 基线迁移
make sync-meta                                      # 同步全市场标的元数据与基本面
# 另开终端分别启动 biz-service / ai-query / pc-web
(cd services/rule-core && mvn -q -DskipTests install)
(cd services/biz-service && mvn spring-boot:run)    # :23026
make run-ai-query                                   # :23041
make web-install && make web-dev-pc                 # :23031 -> http://localhost:23031
```

验证 Lite 端到端冒烟（可选先按 [quickstart-tutorial.md](docs/ops/deploy/quickstart-tutorial.md) 执行日频指标与四维评分脚本）：

```bash
python3 scripts/ops/smoke_e2e.py --mode lite
```

详见 [lite.md](docs/ops/deploy/lite.md)、[quickstart-tutorial.md](docs/ops/deploy/quickstart-tutorial.md) 与 [middleware-guide.md](docs/ops/deploy/middleware-guide.md)。

### 模式二：完整实时行情与预警链路

```bash
make up                                             # PG 18 + Redis 8.2 + Kafka 4.4 + ClickHouse 26.8
make migrate-all
# 按需另开终端启动 4 个 Go 服务 + Java + Python + Web
make run-hq-gateway                                 # :23021（可配 HQ_GATEWAY_SOURCE=sim 或 eastmoney）
make run-market-worker                              # :23022（默认 MARKET_WORKER_COMPUTE_MODE=go；可选 flink）
make run-notify                                     # :23023（内置 Outbox 中继 + 多端点 Hooks）
make run-ws-gateway                                 # :23024
(cd services/rule-core && mvn -q -DskipTests install)
(cd services/biz-service && mvn spring-boot:run)    # :23026
make run-ai-query                                   # :23041
make web-install && make web-dev-pc                 # :23031
```

按需叠加 APISIX 边缘网关、Flink 流计算、可观测栈与状态页：

```bash
docker compose -f deploy/docker-compose.yml --profile edge --profile flink --profile obs --profile status up -d
```

### 本地门禁与质量验证

```bash
make check                                          # proto lint / 格式 / go.mod / 迁移 / 断链 / Go vet & test
(cd services/rule-core && mvn -q test)              # 共享规则核心单测
(cd services/biz-service && mvn -q test)            # Java 业务服务单测
(cd services/flink && mvn -q test)                  # Flink 流计算算子单测
python3 -m pytest services/ai-query/app/tests -q    # Python AI 查询测试
make web-check && (cd web && npm run build)         # Biome + tsc + Vitest + 三端构建
make k8s-check                                      # K8s 安全加固检查与全量 kustomize 渲染
make audit && bash scripts/security/verify-pins.sh  # 四栈漏洞审计 + 8 份 Dockerfile digest 校验
```

---

## 文档导航（按角色直达）

| 角色 / 场景 | 推荐入口 |
|---|---|
| 初次上手 / 本地启动 | [quickstart-tutorial.md](docs/ops/deploy/quickstart-tutorial.md) → [lite.md](docs/ops/deploy/lite.md) → [middleware-guide.md](docs/ops/deploy/middleware-guide.md) |
| 架构全景与技术决策 | [docs/README.md](docs/README.md) → [01-overview.md](docs/architecture/01-overview.md) → [02-system-architecture.md](docs/architecture/02-system-architecture.md) → [07-adr.md](docs/architecture/07-adr.md) → [08-adr-v1-perf-scoring.md](docs/architecture/08-adr-v1-perf-scoring.md) |
| 接口开发与安全契约 | [web/README.md](web/README.md) → [03-data-and-contracts.md](docs/architecture/03-data-and-contracts.md) → [05-security-and-api.md](docs/architecture/05-security-and-api.md) |
| 产品能力与配额体系 | [01-ai-screener-and-hooks.md](docs/product/01-ai-screener-and-hooks.md) → [02-plans-and-channels.md](docs/product/02-plans-and-channels.md) |
| 生产部署 / SRE / 应急 | [docs/ops/README.md](docs/ops/README.md) → [deploy/k8s/README.md](deploy/k8s/README.md) → [deploy/terraform/README.md](deploy/terraform/README.md) → [release-rollback.md](docs/ops/runbooks/release-rollback.md) |

---

## 仓库目录结构

| 目录 | 说明 |
|---|---|
| `services/` | 全部后端服务与流计算：`ai-query`（Python，含统一 `/api/v1/scores/*`）、`rule-core` / `biz-service` / `flink`（Java `21`）、**4 个 Go 服务** `hq-gateway`（含 RUM）/ `market-worker`（扇出 + CK 入库 + 可插拔计算引擎）/ `ws-gateway` / `notify`（含 Outbox 中继） |
| `packages/` | 纯 Go 共享基础包（`contract`、`kafkax`、`secretx`、`obs`、`resilience`、`httpx`、`configx`、`featureflags`） |
| `web/` | 前端独立 Monorepo（`apps/{pc-web,h5,admin}` + `packages/{shared,api-client,web-core}`），详见 [web/README.md](web/README.md) |
| `proto/` | 公共 Protobuf 消息契约、`buf*.yaml` 及 4 份跨语言条件夹具（`proto/fixtures/conditions/{valid_rule,invalid_rule,valid_query,invalid_query}.json`） |
| `migrations/` | 绿地基线迁移（4 位零填充命名）：`migrations/postgres/0001_init.sql`（PG `18`、`pg_trgm`、20 张表/UUIDv7）、`migrations/clickhouse/0001_init.sql`（minmax 跳数索引、`stock_daily_score`、90 天 `alert_event_detail` 归档表） |
| `deploy/` | 部署与基础设施：`docker/`、`docker-compose*.yml`、`apisix/`、`k8s/`（[README](deploy/k8s/README.md)）、`observability/`、`terraform/`（[README](deploy/terraform/README.md)）、`status-page/` |
| `scripts/` | 运维、回填、日频指标/评分、对账、迁移、备份恢复、供应链与安全检查、文档断链校验、动效渲染、压测与回归测试（`scripts/tests/`） |
| `docs/` | 三大活跃文档域（`architecture/`、`product/`、`ops/`）与动效资源（`assets/`），总入口见 [docs/README.md](docs/README.md) |

---

## 免责声明与许可证

- **业务边界**：仅提供行情展示、技术指标计算、条件预警、AI 条件筛选、客观统计评分与消息触达；**不做实盘交易、投资建议或资金托管**，所有输出均**不构成投资建议**。
- **许可证**：本项目基于 [Apache-2.0](LICENSE) 协议开源，行情数据来自公开免费接口与内置模拟源。

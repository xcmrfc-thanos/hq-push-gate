<div align="center">

<p align="center">
  <img src="docs/assets/banner.apng" width="960" alt="hq-push-gate 智析平台"/>
</p>

# 智析平台 · hq-push-gate

**AI 智能选股（AIQuery） · 实时行情扇出 · 策略雷达与多端点 Hooks 秒级推送**

[![Go](https://img.shields.io/badge/Go-1.27.4-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev)
[![Java](https://img.shields.io/badge/Java_21-Spring_Boot_4.1.4_%7C_Flink_2.3.1-E6526F?style=for-the-badge&logo=apacheflink&logoColor=white)](https://flink.apache.org)
[![Python](https://img.shields.io/badge/Python-3.13_FastAPI-3776AB?style=for-the-badge&logo=python&logoColor=white)](https://fastapi.tiangolo.com)
[![React](https://img.shields.io/badge/React-19_Node_24-61DAFB?style=for-the-badge&logo=react&logoColor=black)](https://react.dev)
[![Kafka](https://img.shields.io/badge/Kafka-4.4_KRaft-231F20?style=for-the-badge&logo=apachekafka&logoColor=white)](https://kafka.apache.org)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-18-4169E1?style=for-the-badge&logo=postgresql&logoColor=white)](https://www.postgresql.org)
[![ClickHouse](https://img.shields.io/badge/ClickHouse-26.8_LTS-FFCC01?style=for-the-badge&logo=clickhouse&logoColor=black)](https://clickhouse.com)
[![Redis](https://img.shields.io/badge/Redis-8.2-DC382D?style=for-the-badge&logo=redis&logoColor=white)](https://redis.io)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue?style=for-the-badge&logo=apache&logoColor=white)](LICENSE)

`≥ 100K tick/s` · `预警 P99 < 2s` · `WS 百万连接架构` · `多轮 AI 选股` · `多端点 Hooks 推送` · `全链路 OTel 追踪`

**[文档导航](docs/README.md)** ｜ **[AI 选股与 Hooks 方案](docs/product/14-AI选股与Hooks订阅核心演进方案.md)** ｜ **[架构蓝图](docs/architecture/02-总体架构设计.md)** ｜ **[ADR-001~048](docs/architecture/03-架构决策记录-ADR.md)** ｜ **[运维手册](docs/ops/README.md)** ｜ **[变更日志](CHANGELOG.md)**

</div>

---

## 核心能力

- **🤖 AI 智能选股（`services/ai-query`）**：多渠道 LLM 网关（加权轮询 + 熔断故障转移 + 全局/用户/IP 原子日配额 + `jti` 吊销校验）；支持 20 类白名单条件（实时行情 + MA/MACD/RSI/阶段新高/连涨等日频指标 + 2 层 `all/any` 组合）+ 16 种排序（基础行情 + 基本面/指标扩展）+ 14 项板块/基本面/资金流过滤、30 天频次预览与多轮追问；全参数化 `multipart/form-data` 直查 ClickHouse `stock_snapshot_latest` 与 `stock_daily_indicator` 宽表；条件解析缓存与确定性客观盘面汇总。
- **🪝 策略雷达与多端点 Hooks（`services/biz-service` + `services/notify`）**：实时个股规则与全市场动态选股池雷达（`MarketCalendar` / `AiScreenerClient` / `RadarCooldownStore` / `RadarDispatcher`）统一支持自定义多端点（HMAC v2 Webhook / 飞书 / 钉钉 / 企业微信 / 邮件 / 短信）、变量模板、单雷达细粒度锁、批量冷却、入池/离池通知、静默时段与聚合推送、`alert-inbox` 72h 可靠投递与 ACK 补拉、跨语言 `SecretBox`（AES-256-GCM）凭据加密与 IPv4/IPv6 全链路 SSRF 防护。
- **⚡ 流式计算与海量实时推送（`services/flink` + `quote-push` + `ws-gateway`）**：Flink `2.3.1` `KeyedCoProcessFunction` 分片规则匹配（`ProtoTypeSerializer` 去 Kryo + `rule_bcast` 日志压缩 + `withIdleness` 定时过期清理 + `once` 自动回写闭环）与 Watermark 防乱序 K 线聚合；`quote-push` 200ms 合并刷 Redis 快照并批量扇出 64 固定槽位；`ws-gateway` 64 分片 Hub + 一次性 `ws-ticket` + 权益差频（free 10s / vip 3s）+ 租约 fencing 校验 + 优雅排空停机。

---

## 实时主链路 · Hot Path

<p align="center">
  <img src="docs/assets/pipeline.apng" width="960" alt="实时主链路 · HOT PATH"/>
</p>

## 系统总体架构 · V3.0

<p align="center">
  <img src="docs/assets/architecture.apng" width="960" alt="HQ-PUSH-GATE 系统总体架构"/>
</p>

<details>
<summary>展开四条主链路速查（纯文本，Gitee / 终端可读）</summary>

```text
1. 实时行情扇出：东财/sim → hq-gateway → Kafka(tick_raw) → quote-push(200ms合并) → Redis 8.2 + ws_push(64槽) → ws-gateway → PC/H5
2. 规则预警闭环：biz-service → PG 18(Outbox) → outbox-publisher → Kafka(rule_bcast compact) → Flink 2.3.1(KeyedCoProcess) → alert_event → notify(alert-inbox 72h) → ws-gateway / 多端点 Hooks
3. AI 选股与雷达：PC/H5 → APISIX 3.21(JWT+X-User-Id) → ai-query(Python 3.13 + LLM 熔断网关) → ClickHouse 26.8 宽表 + PG 18 → 策略雷达(biz-service) → notify 多端点 Hooks
4. 全链路可观测：Go / Java(OTel Agent 2.34) / Python / Flink / RUM → OTel Collector 0.167 → Tempo 3.1 + Prometheus 3.13 + Loki 3.7 + Alloy 1.23 + Grafana 13.4
```

</details>

---

## 快速开始

### 前置依赖
Go `1.27.4` · JDK `21`（biz-service 与 Flink 统一 Java 21 LTS）· Node `24.x` · Python `3.13` · Docker Compose

### 模式一：4C8G 单机轻量模式（专注 AI 选股 + 策略雷达 + 多端点 Hooks）
```bash
make up-lite                     # 仅启 PostgreSQL 18 + Redis 8.2 + ClickHouse 26.8
make migrate-all                 # 应用版本化迁移（PG V1~V6 + CK V1~V4）
make sync-meta                   # 同步全市场标的元数据与基本面
make run-ai-query                # 启动 ai-query (23041)
make web-dev-pc                  # 启动 PC 前端 (23031)
```
详见 [deploy/LITE-单机轻量部署指南.md](deploy/LITE-单机轻量部署指南.md)。

### 模式二：完整实时行情与预警链路
```bash
make up                          # 启动 PG 18 / Redis 8.2 / Kafka 4.4 / ClickHouse 26.8
make migrate-all
make run-hq-gateway              # 23021（可配 HQ_GATEWAY_SOURCE=sim 或 eastmoney）
make run-quote-push              # 23022
make run-notify                  # 23023
make run-ws-gateway              # 23024
make run-outbox-publisher        # 23025
make run-ingest-worker           # 23027
(cd services/biz-service && mvn spring-boot:run)   # 23026
make web-install && make web-dev-pc                # 23031
```
Flink 作业构建提交、K 线回填、APISIX 边缘网关与观测栈启动见 [docs/ops/README.md](docs/ops/README.md)。

### 本地四门禁与供应链安全验证
```bash
make check                                         # buf lint + gofmt + go.mod + 迁移与文档断链校验 + Go vet/test
python3 -m pytest services/ai-query/app/tests -q   # Python AI 查询测试
(cd services/biz-service && mvn -q test)           # Java 业务服务测试
(cd services/flink && mvn -q test)                 # Flink 流计算算子测试
make web-check && (cd web && npm run build)        # Biome + tsc + Vitest + 三端构建
make audit && bash scripts/security/verify-pins.sh # 四栈漏洞审计 + 8 个 Dockerfile digest 校验
```

---

## 仓库目录结构

| 目录 | 说明 |
|---|---|
| `services/` | 全部后端服务与流计算：`ai-query`（Python）、`biz-service` / `flink`（Java）、`hq-gateway` / `quote-push` / `ws-gateway` / `notify` / `outbox-publisher` / `ingest-worker` / `rum-collector`（Go） |
| `packages/` | 纯 Go 共享基础包（`contract`、`kafkax`、`secretx`、`obs`、`resilience`、`httpx`、`configx`、`featureflags`） |
| `web/` | 前端独立 Monorepo（`apps/{pc-web,h5,admin}` + `packages/{shared,api-client,web-core}` + `package.json`/`biome.json`/`vitest.config.ts`） |
| `proto/` | 公共 Protobuf 消息契约、`buf*.yaml` 配置及跨语言测试夹具（`fixtures/conditions.v2.json`） |
| `migrations/` | 数据库版本化迁移（`postgres/` V1~V5、`clickhouse/` V1~V4、`doris/` V1~V2） |
| `deploy/` | 全部部署与基础设施：`docker/`（含 `flink.Dockerfile` 等 5 份业务镜像）、`docker-compose*.yml`、`apisix/`、`k8s/`、`observability/`、`terraform/`、`status-page/` |
| `scripts/` | 运维、回填、日频指标、对账、迁移、备份恢复、供应链扫描、文档断链校验、动效图渲染与压测工具（`bench/{tick-source,ws-bench}`） |
| `docs/` | 四象限文档体系（`architecture/`、`product/`、`ops/`、`plans/archive/`）与高清动效资源（`assets/`），总入口见 [docs/README.md](docs/README.md) |

---

## 免责声明与许可证

- **业务边界**：仅提供行情展示、技术指标计算、条件预警、AI 条件筛选与消息触达；**不做实盘交易、买卖点推荐或资金托管**，所有输出均**不构成投资建议**。
- **许可证**：本项目基于 [Apache-2.0](LICENSE) 协议开源，行情数据来自公开免费接口与内置模拟源。

# 文档导航（hq-push-gate v1.0.0）

> 返回 [仓库总览 README.md](../README.md) ｜ 版本记录 [CHANGELOG.md](../CHANGELOG.md) ｜ 运维手册 [ops/README.md](ops/README.md)

本仓库文档按 **三大活跃域** 组织，采用连续英文 `kebab-case` 命名，所有契约、版本与架构边界均与 `v1.0.0` 代码库保持单一事实源同步。

---

## 按场景快速直达

| 你想做什么 | 直接打开 |
|---|---|
| 从零在本地跑起来（Lite / Full） | [ops/deploy/quickstart-tutorial.md](ops/deploy/quickstart-tutorial.md) |
| 了解系统全景与四条主链路 | [architecture/01-overview.md](architecture/01-overview.md) · [architecture/02-system-architecture.md](architecture/02-system-architecture.md) |
| 查 REST API、WS 协议、Topic 与错误码 | [architecture/03-data-and-contracts.md](architecture/03-data-and-contracts.md) · [architecture/05-security-and-api.md](architecture/05-security-and-api.md) |
| 执行数据库迁移与排查约束 | [ops/deploy/migrations.md](ops/deploy/migrations.md) |
| 部署 K8s / Terraform / 调优中间件 | [deploy/k8s/README.md](../deploy/k8s/README.md) · [deploy/terraform/README.md](../deploy/terraform/README.md) · [ops/deploy/middleware-guide.md](ops/deploy/middleware-guide.md) |
| 查监控指标、日志、RUM 与外网拨测 | [ops/observability/observability.md](ops/observability/observability.md) · [ops/observability/loki.md](ops/observability/loki.md) · [ops/observability/rum.md](ops/observability/rum.md) |
| 故障应急值班、止损、发布与回滚 | [ops/runbooks/oncall.md](ops/runbooks/oncall.md) · [ops/runbooks/stop-loss.md](ops/runbooks/stop-loss.md) · [ops/runbooks/release-rollback.md](ops/runbooks/release-rollback.md) |

---

## 1. 架构与冻结契约（`architecture/`）

> 长期稳定；涉及 Protobuf、Kafka Topic、告警 ID 或关键技术选型变更须新增 ADR。

| 文档 | 内容 |
|---|---|
| [01-overview.md](architecture/01-overview.md) | 项目定位、目标指标、业务边界与系统全景 |
| [02-system-architecture.md](architecture/02-system-architecture.md) | 分层架构、四条主链路数据流与高可用/高性能/高并发设计 |
| [03-data-and-contracts.md](architecture/03-data-and-contracts.md) | Protobuf、Kafka Topic、PG/CK DDL（含 90 天 `alert_event_detail`）、REST API、WS 协议、事件幂等与回放 |
| [04-capacity-and-perf.md](architecture/04-capacity-and-perf.md) | 容量模型、集群资源预算与压测基准场景 |
| [05-security-and-api.md](architecture/05-security-and-api.md) | 报文信封、错误码表、鉴权矩阵、AK/SK 防重放与凭据加密 |
| [06-slo-and-baseline.md](architecture/06-slo-and-baseline.md) | SLO 基线、规模演进阶段（阶段 0~5）、投递语义与集群验收口径 |
| [07-adr.md](architecture/07-adr.md) | ADR-001 ~ ADR-048 关键技术决策、演进边界与运行时大升级记录 |
| [08-adr-v1-perf-scoring.md](architecture/08-adr-v1-perf-scoring.md) | ADR-049 ~ ADR-053：3 MB 内存快照、四维评分、`0001_` 迁移、Go 7→4 精简拓扑与可插拔实时计算引擎 |

---

## 2. 产品双核方案（`product/`）

> 聚焦 **AI 智能选股（AIQuery）** + **实时行情与多端点 Hooks 订阅推送** 双核心，不做实盘交易。

| 文档 | 内容 |
|---|---|
| [01-ai-screener-and-hooks.md](product/01-ai-screener-and-hooks.md) | AIQuery（20 类条件/16 种排序/频次预览/多轮追问）与策略雷达/多端点 Hooks 方案及演进边界 |
| [02-plans-and-channels.md](product/02-plans-and-channels.md) | 套餐配额、权益差频矩阵、多渠道投递、开放平台与规则类型体系 |

---

## 3. 运维手册与 Runbook（`ops/`）

完整索引见 [ops/README.md](ops/README.md)，覆盖四个运维域：

- `ops/deploy/`：CD 流水线、[快速启动教程](ops/deploy/quickstart-tutorial.md)、[中间件使用指南](ops/deploy/middleware-guide.md)、单机轻量部署、数据库迁移、Terraform、HPA 指标、特性开关、`ws-gateway` 容量预算
- `ops/observability/`：Prometheus/Grafana/Tempo/OTel、Loki + JSON 日志、探针拨测、前端 RUM、公开状态页
- `ops/runbooks/`：备份恢复、混沌演练、压测执行、发布与回滚、值班升级、故障止损、复盘模板
- `ops/security/`：APISIX 网关、防滥用与 LLM 配额、TLS 证书、密钥轮换、安全上下文与 RBAC、供应链安全、隐私合规与数据保留

---

## 4. 关联文档

- 仓库总览与快速开始：[README.md](../README.md)
- 版本变更日志：[CHANGELOG.md](../CHANGELOG.md)
- 前端 Monorepo 说明：[web/README.md](../web/README.md)
- Kubernetes 部署拓扑：[deploy/k8s/README.md](../deploy/k8s/README.md)
- Terraform AWS 骨架：[deploy/terraform/README.md](../deploy/terraform/README.md)

---

## 5. 文档治理与自动化门禁

| 规则 / 脚本 | 说明 |
|---|---|
| `scripts/docs/check-links.py` | 校验 `README.md`、`CHANGELOG.md`、`web/README.md`、`docs/**/*.md`、`deploy/**/*.md` 的相对链接与反引号仓库路径 |
| `scripts/security/check-file-lines.py` | 强制所有受追踪文本文件 `<= 600` 行（新增大主题须拆篇续写） |
| `scripts/security/check-clean-v1.py` | 禁止遗留旧扁平文档路径与废弃阶段标记 |
| `scripts/docs/render_assets.py` | 将 `docs/assets/*.svg` 渲染为 2x Retina `.png` 与 `.apng` 动效资产（修改 SVG 后必重跑） |
| 冻结契约变更 | Protobuf、Kafka Topic、告警 ID、JWT 边界、验收线或技术栈变更须先新增 ADR |

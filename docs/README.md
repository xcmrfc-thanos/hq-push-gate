# 文档导航（hq-push-gate）

本仓库文档按 **四象限生命周期** 组织，将“长期稳定的架构/契约”、“核心产品方案”、“运维手册”与“阶段性计划归档”彻底分离，避免重复维护。

---

## 1. 架构与冻结契约（`architecture/`）

> 长期稳定，涉及 Protobuf / Kafka Topic / 告警 ID 等冻结项变更须新增 ADR。

| 文档 | 内容 |
|---|---|
| [00-总览](architecture/00-总览.md) | 项目定位、目标指标、业务边界与系统全景 |
| [02-总体架构设计](architecture/02-总体架构设计.md) | 七层架构、数据流、高可用/高性能/高并发专题 |
| [03-架构决策记录-ADR](architecture/03-架构决策记录-ADR.md) | ADR-001 ~ ADR-048 全部关键技术选型、演进边界与 2026-12 全栈升级封板 |
| [04-数据模型与接口契约](architecture/04-数据模型与接口契约.md) | Protobuf、Kafka Topic、PG/CK/Doris DDL、REST API、WS 协议、事件幂等与回放 |
| [05-容量规划与性能压测方案](architecture/05-容量规划与性能压测方案.md) | 容量模型、集群资源预算与压测场景 |
| [07-设计基线与验收口径](architecture/07-设计基线与验收口径.md) | 冻结基线、资源档位、投递语义与 U3 验收口径 |
| [11-接口与安全规范](architecture/11-接口与安全规范.md) | 报文信封、错误码表、鉴权矩阵、AK/SK 防重放与凭据加密 |

---

## 2. 产品双核方案（`product/`）

> 当前聚焦 **AI 智能选股（AIQuery）** + **实时行情与 Hooks 订阅推送** 双核心。

| 文档 | 内容 |
|---|---|
| [14-AI选股与Hooks订阅核心演进方案](product/14-AI选股与Hooks订阅核心演进方案.md) | AIQuery v3（20 类条件/16 种排序/频次预览/多轮追问/宽表与指标选股）与策略雷达/多端点 Hooks 演进方案（含 DND、聚合推送、端点健康度与受控回放/背压指标落地状态） |
| [10-商业化与通知渠道设计](product/10-商业化与通知渠道设计.md) | 套餐配额、权益差频矩阵、多渠道投递与开放平台设计 |

---

## 3. 运维手册与 Runbook（`ops/`）

详见 [ops/README.md](ops/README.md)，按四个运维域归类：
- `ops/deploy/`：CD 流水线、数据库迁移、Terraform、HPA 指标、特性开关、WS 容量预算
- `ops/security/`：APISIX 网关、防滥用、TLS 证书、密钥轮换、安全上下文、供应链、隐私合规、LLM 按用户配额
- `ops/observability/`：Prometheus/Grafana/Tempo、Loki 日志、JSON 日志、拨测、RUM、状态页；新增背压/延迟/端点健康指标与告警见 [observability.md](ops/observability/observability.md)
- `ops/runbooks/`：备份恢复、混沌演练、压测手册、值班止损与复盘模板

---

## 4. 计划与历史归档（`plans/`）

> 活跃计划位于 `plans/active/`，执行完结后整体移入 `plans/archive/` 只读归档；当前无进行中计划。

- **已归档**：[plans/archive/product-powerup-2026-12/SPEC.md](plans/archive/product-powerup-2026-12/SPEC.md) — 双核产品跃迁（AIQuery 95 分 + 订阅推送/Hooks 引擎）与全栈协同优化（2 × 12 路并行 Swarm 计划，已完成并归档）
- **已归档**：[plans/archive/deep-hardening-2026-12/SPEC.md](plans/archive/deep-hardening-2026-12/SPEC.md) — 全栈深层漏洞清零、功能补全与设计模式重构（2 × 12 路并行 Swarm 计划，已完成并归档）
- **已归档**：[plans/archive/stack-upgrade-2026-12/SPEC.md](plans/archive/stack-upgrade-2026-12/SPEC.md) — 全栈运行时升级、OpenTelemetry 对齐与第三方漏洞清零（Swarm 2-Wave 计划，已完成并归档）
- **已归档**：[plans/archive/audit-remediation-2026-12/SPEC.md](plans/archive/audit-remediation-2026-12/SPEC.md) — 2026-12 全栈审核整改四波次计划（已全部合入并收口）
- **历史文档**：[plans/archive/](plans/archive/) — 历史需求/路线图/就绪清单归档（原 `01`/`06`/`08`/`09`/`12`/`13`）

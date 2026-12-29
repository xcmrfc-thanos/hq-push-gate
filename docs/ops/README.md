# 运维手册与 Runbook 索引（`docs/ops/`）

> 返回 [文档总导航](../README.md) ｜ [仓库 README](../../README.md) ｜ **故障应急路径**：[oncall.md](runbooks/oncall.md) → [stop-loss.md](runbooks/stop-loss.md) → [release-rollback.md](runbooks/release-rollback.md) → [backup-restore.md](runbooks/backup-restore.md) → [postmortem-template.md](runbooks/postmortem-template.md)

## 1. 部署与交付（`deploy/`）

| 文档 | 说明 |
|---|---|
| [quickstart-tutorial.md](deploy/quickstart-tutorial.md) | 从零上手实战教程：工具链、`.env`、Lite/Full 启动、迁移、日频 4 维评分流水线、E2E 冒烟与 K8s 演进 |
| [middleware-guide.md](deploy/middleware-guide.md) | 中间件部署、调优与排障指南（PG/PgBouncer、CK、Redis、Kafka、Flink、APISIX、可观测与 ES/OLAP 选型边界） |
| [cd.md](deploy/cd.md) | GitHub Actions CI/Release 流水线、11 镜像矩阵、不可变标签与发布边界 |
| [lite.md](deploy/lite.md) | 单机轻量模式部署指南（PG 18 + Redis 8.2 + ClickHouse 26.8） |
| [migrations.md](deploy/migrations.md) | PostgreSQL 18 / ClickHouse 26.8 绿地基线与版本化迁移校验 |
| [terraform.md](deploy/terraform.md) | AWS VPC / RDS / S3 / DNS 模块说明（对应 [deploy/terraform/](../../deploy/terraform/README.md)） |
| [hpa-metrics.md](deploy/hpa-metrics.md) | K8s HPA 与自定义连接数指标配置 |
| [feature-flags.md](deploy/feature-flags.md) | 服务灰度开关（`FF_*`）使用说明 |
| [ws-capacity.md](deploy/ws-capacity.md) | `ws-gateway` 单实例内存、文件句柄与连接上限预算 |

## 2. 可观测性（`observability/`）

| 文档 | 说明 |
|---|---|
| [observability.md](observability/observability.md) | Prometheus / Grafana / Alertmanager / OTel / Tempo 指标、规则与追踪接入全景 |
| [loki.md](observability/loki.md) | Loki + Grafana Alloy 日志采集与跨语言结构化 JSON 日志规范 |
| [probes.md](observability/probes.md) | `/healthz` / `/readyz` 与 blackbox 外网拨测 |
| [rum.md](observability/rum.md) | 前端 RUM 埋点与 `hq-gateway` 内置 `/api/v1/rum` 采集规范 |
| [status-page.md](observability/status-page.md) | 公开状态页与维护页切换步骤 |

## 3. 故障演练与值班手册（`runbooks/`）

| 文档 | 说明 |
|---|---|
| [release-rollback.md](runbooks/release-rollback.md) | 发布、迁移顺序、Flink Savepoint 与应急回滚手册 |
| [backup-restore.md](runbooks/backup-restore.md) | PG 备份、PITR 与恢复演练流程 |
| [chaos.md](runbooks/chaos.md) | 混沌工程故障注入实验方案 |
| [load-test.md](runbooks/load-test.md) | `tick-source` 与 `ws-bench` 压测执行手册 |
| [oncall.md](runbooks/oncall.md) | 值班响应、分级升级与告警处置手册 |
| [stop-loss.md](runbooks/stop-loss.md) | 高危故障快速止损预案（限流、降级、摘流、切源） |
| [postmortem-template.md](runbooks/postmortem-template.md) | 故障复盘模板 |

## 4. 边缘、安全与合规（`security/`）

| 文档 | 说明 |
|---|---|
| [apisix-gateway.md](security/apisix-gateway.md) | APISIX 路由、JWT/WS 鉴权、限流、健康检查与可信 `X-User-Id` 注入 |
| [anti-abuse.md](security/anti-abuse.md) | 验证码、登录锁定、多维限频、可信代理与 LLM 按用户日配额 |
| [cert-tls.md](security/cert-tls.md) | cert-manager / ACME 证书签发与到期监控 |
| [secrets-rotation.md](security/secrets-rotation.md) | `HQ_MASTER_KEYS`、JWT `kid` 密钥环、内部双令牌与网关凭据轮换 |
| [security-context.md](security/security-context.md) | K8s 非 root / 只读根文件系统 / seccomp 加固与管理面 RBAC 审计 |
| [supply-chain.md](security/supply-chain.md) | 8 份生产 Dockerfile digest pin、11 镜像矩阵、Trivy、SBOM 与 cosign 签名 |
| [compliance-privacy.md](security/compliance-privacy.md) | PII 脱敏、数据导出/注销、内部清理接口与保留期 TTL 治理 |

> 运维配套 SQL 脚本位于 [sql/](sql/)。

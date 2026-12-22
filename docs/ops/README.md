# 运维手册与 Runbook 索引（`docs/ops/`）

## 1. 部署与交付（`deploy/`）

| 文档 | 说明 |
|---|---|
| [cd.md](deploy/cd.md) | GitHub Actions 发布流水线（CI/Release）、不可变镜像标签、staging → prod 发布与回滚 |
| [migrations.md](deploy/migrations.md) | PostgreSQL 18 / ClickHouse 版本化迁移与静态校验流程 |
| [terraform.md](deploy/terraform.md) | AWS VPC / RDS / S3 / DNS 模块说明（对应 `deploy/terraform/`） |
| [hpa-metrics.md](deploy/hpa-metrics.md) | K8s HPA 与自定义连接数指标配置 |
| [feature-flags.md](deploy/feature-flags.md) | 服务灰度开关（`FF_*`）使用说明 |
| [ws-gateway-capacity.md](deploy/ws-gateway-capacity.md) | `ws-gateway` 单实例内存与连接上限预算 |

## 2. 边缘、安全与合规（`security/`）

| 文档 | 说明 |
|---|---|
| [apisix-gateway.md](security/apisix-gateway.md) | APISIX 路由、JWT/WS 鉴权、限流与防伪造头策略 |
| [anti-abuse.md](security/anti-abuse.md) | 登录锁定、验证码、限频与可信代理（`HQ_TRUSTED_PROXIES`） |
| [llm-quota-uid.md](security/llm-quota-uid.md) | `ai-query` 按用户/IP/全局日配额与可信 `X-User-Id` 机制 |
| [cert-tls.md](security/cert-tls.md) | cert-manager / ACME 证书签发与到期监控 |
| [secrets-rotation.md](security/secrets-rotation.md) | 应用主密钥（`HQ_MASTER_KEYS`）与 JWT 密钥环轮换 |
| [secrets-rotation-gateway.md](security/secrets-rotation-gateway.md) | 边缘网关凭据轮换流程 |
| [security-context.md](security/security-context.md) | K8s 非 root / 只读根文件系统 / seccomp 加固规范 |
| [rbac.md](security/rbac.md) | 管理面多管理员 RBAC 权限模型 |
| [supply-chain.md](security/supply-chain.md) | 基础镜像 digest pin、Trivy 扫描、SBOM 与 cosign 签名 |
| [compliance-privacy.md](security/compliance-privacy.md) | PII 脱敏、数据导出与账号注销清理流程 |
| [user-data.md](security/user-data.md) | 用户数据内部导出/删除接口契约 |
| [retention.md](security/retention.md) | `alert_record` / `notify_send_log` / `radar_trigger_log` 保留期治理 |

## 3. 可观测性（`observability/`）

| 文档 | 说明 |
|---|---|
| [observability.md](observability/observability.md) | Prometheus / Grafana / Alertmanager / OTel / Tempo 指标与告警全景 |
| [observability-and-ai-quota.md](observability/observability-and-ai-quota.md) | AI 查询与配额专项观测面板与告警 |
| [loki.md](observability/loki.md) | Loki + Grafana Alloy 日志采集配置 |
| [logging-json.md](observability/logging-json.md) | 跨语言结构化 JSON 日志与 `trace_id` 字段规范 |
| [probes.md](observability/probes.md) | `/healthz` / `/readyz` 与 blackbox 外网拨测 |
| [rum.md](observability/rum.md) | 前端 RUM 埋点与 `rum-collector` 采集规范 |
| [status-page.md](observability/status-page.md) | 公开状态页与维护页切换步骤 |

## 4. 故障演练与值班手册（`runbooks/`）

| 文档 | 说明 |
|---|---|
| [oncall.md](runbooks/oncall.md) | 值班响应、分级升级与告警处置手册 |
| [stop-loss.md](runbooks/stop-loss.md) | 高危故障快速止损预案（限流、降级、摘流、切源） |
| [backup-restore.md](runbooks/backup-restore.md) | PG 备份、PITR 与恢复演练流程 |
| [chaos.md](runbooks/chaos.md) | 混沌工程故障注入实验方案 |
| [load-test.md](runbooks/load-test.md) | `tick-source` 与 `ws-bench` 压测执行手册 |
| [postmortem-template.md](runbooks/postmortem-template.md) | 故障复盘模板 |

> 运维配套 SQL 脚本位于 [sql/](sql/)。

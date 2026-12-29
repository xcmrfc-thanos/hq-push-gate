# 值班与应急响应规范（On-Call）

> 适用：hq-push-gate 生产/预发环境。配套：告警规则 `deploy/observability/prometheus/rules/*.yml`，
> 止损手册 `docs/ops/runbooks/stop-loss.md`，发布回滚 `docs/ops/runbooks/release-rollback.md`，
> 复盘模板 `docs/ops/runbooks/postmortem-template.md`，日志检索 `docs/ops/observability/loki.md`，拨测 `docs/ops/observability/probes.md`，
> RUM `docs/ops/observability/rum.md`，指标总览 `docs/ops/observability/observability.md`。

## 1. 角色与职责

| 角色 | 职责 | 兜底 |
|---|---|---|
| 主值班（Primary On-Call） | 15 分钟内响应 critical、30 分钟内响应 warning；分诊、止损、拉群、升级；维护事件时间线 | 无法联系或 15 分钟未响应 → 副值班接管 |
| 副值班（Secondary） | 备份响应；主值班不可用时自动升级；协助跨服务排查 | 24h 内无响应 → 值班经理 |
| 值班经理 / Tech Lead | 决定跨团队升级、对外沟通、是否回滚/停服；批准止损操作 | 事故影响收入/全站不可用时直接介入 |
| 模块 Owner | 对应领域根因修复（实时链路/推送/查询/离线/AI/前端/基础设施） | 主值班在值班群 @ 对应 Owner |
| 事件指挥（Incident Commander, IC） | 事故 >30 分钟或 critical 多告警并发时由值班经理指定，负责协调与决策，不亲自排查 | 值班经理兼任 |

值班交接：每班次结束前在值班群同步未关闭告警、进行中变更、已知风险与观察项（见 §7）。

## 2. 告警分级与响应时限

| 级别 | 定义（合并规则） | 典型告警 | 首次响应 | 升级/通报 | 目标恢复 |
|---|---|---|---|---|---|
| **critical（SEV-1）** | 全站/主链路不可用、数据丢失风险、核心安全或资损风险 | `ServiceDown`、`Api5xxErrorRateCritical`、`ApiLatencyP99Critical`、`DeadLetterGrowing`、`OutboxDeadEvents`、`KafkaConsumerLagCritical`、`KafkaOfflinePartitions`、`FlinkJobRestarting`、`FlinkJobDown`、`NodeDiskSpaceCritical`、`CertificateExpiringCritical`、`BackupJobFailed`、`CnpgBackupFailed`、`ProbeFailingCritical`、`WsAckForwardFailing`（持续） | **15 分钟内**确认并开始止损 | 立即通知值班经理；30 分钟未缓解升级 Tech Lead + 模块 Owner；全站故障同步对外状态页/公告（由值班经理） | 30 分钟内止损/降级，2h 内修复或回滚 |
| **warning（SEV-2）** | 局部能力降级、资源水位预警、积压增长、备份/证书提前预警 | `Api5xxErrorRateHigh`、`ApiLatencyP99High`、`DeadLetterGrowing`（低频）、`NotifyRetryBacklog`、`OutboxPublishFailing`、`IngestWriteErrors`、`WsStaleMessagesSurge`、`QuotePushStalled`、`KafkaConsumerLagHigh`、`KafkaConsumerLagGrowing`、`KafkaUnderReplicatedPartitions`、`KafkaExporterDown`、`FlinkCheckpointFailing`、`FlinkBackpressureHigh`、`FlinkBusyHigh`、`NodeDiskSpaceLow`、`NodeInodeUsageHigh`、`PvcUsageHigh`、`CertificateExpiringSoon`、`CertificateNotReady`、`BackupCronJobStale`、`BackupCronJobSuspended`、`CnpgBackupMissing`、`ProbeFailing`、`ProbeLatencyHigh`、`ProbeTLSExpiringSoon`、`RumApiFailureRateHigh`、`RumJsErrorSurge`、`RumFirstScreenSlow`、`HqNamespaceQuotaHigh`、`ObservabilityComponentDown` | **30 分钟内**确认 | 2 小时内未恢复或持续恶化 → 升级为 critical 流程 | 当班内处理/观察；需跨天跟踪的建单 |
| **info（SEV-3）** | 仅记录趋势、无需即时处置 | `AlertOfflineBacklog`、`CertManagerAbsent` | 下一工作时段评估 | 值班周报/看板跟踪 | 按迭代排期 |

判定原则：

- 同一根因触发多条告警时按最高级别处理并合并为一个事件（避免告警风暴）。
- 用户可感知的功能不可用、数据不可恢复风险、监控/日志完全失明，即使指标未标 critical 也按 critical 处理。
- 告警规则不确定（指标名需联调、新上线观测组件）时先按 warning 分诊，确认后补规则/文档。

## 3. 升级路径（Escalation）

```text
Alertmanager ──> 值班群/电话（Primary）
   │ 15m 未 ACK 或 critical
   ▼
Secondary ──> 值班经理 / Tech Lead ──> 模块 Owner（实时/推送/查询/离线/AI/前端/基础设施）
   │ 影响收入、全站不可用、数据丢失、合规/安全事件
   ▼
CTO / 对外沟通负责人 + 客户成功（状态页/公告）
```

必须升级的情形：

1. 全站 5xx >5% 或 P99 >5s 持续 5 分钟（`Api5xxErrorRateCritical` / `ApiLatencyP99Critical`）；
2. 告警事件丢失/死信持续增长（`DeadLetterGrowing`、`OutboxDeadEvents`）或 Kafka 离线分区；
3. 磁盘 >92%、证书 <7 天且续期失败、备份连续失败（RPO 风险）；
4. 多地域拨测同时失败（`ProbeFailingCritical`，可能 DNS/证书/入口故障）；
5. 任何需要改配置/回滚/停服的止损操作（见 `docs/ops/runbooks/stop-loss.md`）需值班经理批准；
6. 30 分钟内无法定位根因，或影响面在扩大。

## 4. 告警处理标准流程

1. **确认（ACK）**：在 Alertmanager / 值班群确认告警，声明"我接手 <事件名>，时间 HH:MM"。
2. **分诊（Triage）**：按 `docs/ops/observability/observability.md` 告警分组快速定位归属：
   - 入口/公网：`hq-edge-sli`、`hq-probes`、`hq-certificates`；
   - 链路：`hq-availability`、`hq-pipeline`、`hq-flink`、`hq-kafka`；
   - 数据可靠性：`hq-alert-reliability`、`hq-backup`；
   - 容量/观测：`hq-infra-capacity`、`hq-rum`。
3. **止血优先**：用户影响 > 根因定位。按 `docs/ops/runbooks/stop-loss.md` 选择降级/回滚/限流/扩容。
4. **并行排查**：
   ```bash
   # 服务健康与指标
   curl -fsS http://<service>:<port>/readyz && curl -fsS http://<service>:<port>/metrics | head
   kubectl -n ns-realtime get pods -o wide
   kubectl -n ns-push logs deploy/notify --tail=100
   # 日志检索（Grafana Explore → Loki，见 docs/ops/observability/loki.md）
   # 指标/告警
   open http://<prometheus>:9090/alerts
   # 外部拨测
   open http://<prometheus>:9090/targets   # job=blackbox-http
   ```
5. **记录时间线**：在事件记录/复盘模板中记录开始时间、发现方式、每步操作与结果。
6. **恢复确认**：核心 SLI（5xx 比例、P99、死信、lag、拨测成功率）回到阈值内并稳定 ≥30 分钟；检查积压是否自然消化，必要时按 runbook 补拉/重放。
7. **收尾**：非 trivial 事件（critical 或影响用户 >15 分钟）24h 内产出复盘（`docs/ops/runbooks/postmortem-template.md`），行动项建单跟踪。

## 5. 常用联系与查询入口（占位由部署环境注入）

| 项 | 位置/说明 |
|---|---|
| 告警通知接收 | `deploy/observability/alertmanager/alertmanager.yml`（生产替换真实 webhook/钉钉/企微/短信，禁止提交凭据） |
| Grafana | `http://<grafana>/`（数据源：Prometheus `hq-prom`、Loki `hq-loki`、Tempo `hq-tempo`） |
| Prometheus 告警/目标 | `http://<prometheus>:9090/alerts`、`/targets` |
| 日志 | Grafana Explore → Loki（`trace_id`/`service`/`level` 检索，见 `docs/ops/observability/loki.md`） |
| 链路 | Grafana Explore → Tempo（trace 查询） |
| 发布/回滚 | `docs/ops/runbooks/release-rollback.md` |
| 死信/outbox 重放 | `python3 scripts/ops/replay_dlq.py --mode outbox --limit 100 --dry-run`（确认后 `--apply`） |
| 数据备份 | `scripts/backup/backup.sh`（备份未落对象存储前，禁止删除本地备份目录） |

## 6. 值班禁止事项

- 禁止在未确认影响面/未备份时执行破坏性运维（清数据、强制重放、批量删消息、直接改生产数据库）。
- 禁止绕过变更流程热改生产配置；紧急止损按 `docs/ops/runbooks/stop-loss.md` 记录命令与时间，事后补变更记录。
- 禁止在公共渠道粘贴密钥、token、手机号/邮箱等敏感信息；日志与告警截图需脱敏。
- 禁止无酒（无监控/无日志）变更上线；观测组件故障期间的生产变更需值班经理批准。

## 7. 交接清单（Handoff）

- [ ] 当前未关闭告警（名称、级别、持续时长、处置进展）
- [ ] 进行中的降级/止损操作与恢复条件（如临时限流、关闭某功能、手工暂停 CronJob）
- [ ] 最近发布/回滚记录与已知风险（含证书/备份/磁盘水位）
- [ ] 待补观测项：指标名需联调、告警接收地址、拨测地域缺失、RUM 路由未接等
- [ ] 待跟进复盘行动项（链接与 Owner）

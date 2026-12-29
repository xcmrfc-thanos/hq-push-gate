# 止损、降级与回滚决策手册

> 原则：**先止血、后定位**。任何止损操作需值班经理或 Tech Lead 批准（全站 critical 可先执行再同步），
> 记录操作命令、时间与恢复条件。回滚标准流程见 `docs/ops/runbooks/release-rollback.md`，
> 分级与升级见 `docs/ops/runbooks/oncall.md`。

## 1. 决策树（按现象）

| 现象/告警 | 先判断 | 首选止损 | 降级/备选 | 禁止/注意 |
|---|---|---|---|---|
| 发布后 5xx 飙升 / 接口报错（`Api5xxErrorRate*`、`ServiceDown`） | 是否与最近一次发布/迁移时间相关 | **回滚最近变更**（`kubectl rollout undo`，或重新 `kubectl apply -k` 上一版本 tag）；Go/Java/Python/Web 按 RUNBOOK §4.1 | 回滚镜像 tag / 关闭新功能开关（如 `HQ_RADAR_ENABLED=false`、`HQ_BENCH_ENABLED=false`） | 迁移遵循 Expand & Contract，禁止直接回滚已执行 SQL；先确认向后兼容 |
| 公网入口 TLS/证书异常（`CertificateExpiringCritical`、`CertificateNotReady`、`ProbeTLSExpiringSoon`） | 证书是否已到期/未就绪 | 触发/修复 cert-manager 续期；紧急替换 APISIX TLS Secret 为有效证书 | 临时切到备用域名/证书；缩短 DNS TTL | 禁止提交私钥；轮换后验证 `openssl s_client` 与拨测 |
| 延迟高（`ApiLatencyP99Critical`、`FlinkBackpressureHigh`、`FlinkBusyHigh`） | 瓶颈在 DB/CK、LLM、Flink、WL 或 WS | 限制流量入口（APISIX `limit-count`/`limit-req` 下调）；临时关闭非核心入库/归档开关（`MARKET_WORKER_ENABLE_INGEST=false` / `MARKET_WORKER_ENABLE_ALERT_ARCHIVE=false` 并滚动 `market-worker`，需确认保留 Kafka offset） | 关闭 AI/重查询入口（APISIX 对 `/api/v1/ai/*` 增加限流或 503 维护响应）；扩容无状态副本（HPA/手动 scale） | 不得先扩容掩盖 DB/连接池瓶颈；扩 WS 注意槽位租约上限（64 槽） |
| 死信/告警丢失风险（`DeadLetterGrowing`、`OutboxDeadEvents`） | 死信原因（下游不可用/数据坏/重试耗尽） | 暂停问题消费/发布或隔离失败消息；保 offset，不跳过；按 runbook 修复下游 | 死信重放前先 dry-run：`python3 scripts/ops/replay_dlq.py --mode outbox --limit 100 --dry-run`（确认后 `--apply`） | 禁止清空 dead_letter Topic 或删除 notify 死信表；保留现场供审计 |
| Kafka lag 高/离线分区（`KafkaConsumerLagCritical`、`KafkaOfflinePartitions`） | 消费者阻塞还是 broker 故障 | broker 故障：恢复 broker/分区副本；消费者阻塞：扩容消费副本或修复下游（CK/Redis/PG） | 降级非核心流（暂停告警归档/离线 `30-jobs` CronJob），保障实时告警链路 | 不推高 `max.poll` 硬重启消费组导致重平衡风暴；不删 Topic |
| 磁盘满（`NodeDiskSpaceCritical`、`PvcUsageHigh`） | 日志/镜像/数据/PVC 增长 | 清理非关键日志/旧镜像/临时文件，扩容 PVC/云盘；确认 Loki 保留与容器日志轮转 | 临时下调日志采集范围/保留期（改 Loki 配置重启）；转移/归档旧备份 | 不得直接删除 PostgreSQL/ClickHouse/Kafka 数据目录；删除前确认已有可恢复备份 |
| 备份失败（`BackupJobFailed`、`BackupCronJobStale`） | 凭据/网络/磁盘 | 手动执行并观察 `PGPASSWORD=... bash scripts/backup/backup.sh`；修复 CronJob/Secret/存储 | 临时降频并记录 RPO 风险；确保上次备份可恢复 | 备份失败不代表可以跳过备份；恢复演练前保留当前库只读/快照 |
| WS 推送中断/大量旧实例消息（`QuotePushStalled`、`WsStaleMessagesSurge`、`WsAckForwardFailing`） | Redis 租约/路由索引、`market-worker`/`ws-gateway` 版本 | 检查 Redis 与槽位租约；必要时逐实例重启/回滚 `ws-gateway`（preStop + drain 60s） | 降级行情推送，保留告警推送高优队列；对入口限流减少重连风暴 | 禁止一次性重启全部 WS 实例（重连风暴）；确认槽位租约释放 |
| 前端白屏/JS 报错激增（`RumJsErrorSurge`、`RumApiFailureRateHigh`、`RumFirstScreenSlow`） | 最近前端发版或 CDN/接口故障 | **回滚 Web 镜像**（`kubectl -n ns-web rollout undo deploy/web`）或回滚静态资源版本；检查 `/api` 错误率 | 降级复杂页面/关闭有问题的前端实验功能；CDN 回源检查 | 回滚后验证 index.html no-cache 与 hash 资源 404 不缓存 |
| 外部拨测失败（`ProbeFailingCritical` 多地域） | 全局 DNS/证书/入口 vs 单地域 | 先看多地域是否同时失败：同时失败按全站入口故障处理；单地域查运营商/DNS/探测源 | 切换 DNS 到备用入口/地域；临时调低探测频率减少误报 | 单地域失败不要立即全站切流；确认探针自身网络 |
| 观测组件故障（`ObservabilityComponentDown`） | Loki/Alloy/Prometheus/blackbox/rum 单组件挂 | 重启组件、检查存储/权限/PVC；恢复采集后再继续排障 | 临时用 `kubectl logs`/`docker logs` 兜底；暂停依赖观测的发布 | 监控失明期间禁止无审批的生产变更 |
| LLM/外部渠道故障（`ai-query` 503、notify 渠道降级） | 是否触发渠道熔断/LLM 冷却 | 依赖已有降级：短信降级邮件、LLM 通道冷却与日限；必要时关闭 AI 入口 | APISIX 对 `/api/v1/ai/*` 维护响应；通知渠道切换到备用通道（配置热加载） | 不要绕过每日额度/熔断保护直接重放大量通知 |
| 安全/凭据泄漏（疑似） | 范围与影响 | 立即轮换密钥/停用泄露凭据（`HQ_INTERNAL_TOKEN`、`HQ_JWT_SECRET`、`HQ_MASTER_KEYS`、通知渠道 secret） | 网关阻断可疑来源 IP；保留日志审计 | 按安全事件流程升级；仓库与日志中禁止出现真实密钥 |

## 2. 降级优先级（保什么、弃什么）

冻结基线（`docs/architecture/06-slo-and-baseline.md`）下，故障时资源与流量优先级：

1. **告警事件链路**（`alert_event -> notify -> ws_push` 告警优先队列）——最高，不得被行情挤掉；
2. **行情接入与推送**（`hq-gateway -> tick_raw -> market-worker -> ws-gateway`）——可丢旧保新；
3. **查询 API**（登录、规则、行情快照/K线、告警列表）；
4. **AI 选股 / 策略雷达 / Hooks 投递**——可临时限流或关闭（`HQ_RADAR_ENABLED=false`、APISIX 限流/维护响应）；
5. **归档/离线任务**（ClickHouse `alert_event_detail` 归档、`ns-offline` 下 `30-jobs` CronJob、补数）——可暂停，恢复后补跑；
6. **非关键观测/调试**（RUM 采样、bench、非必要日志）——可降采样/暂停。

APISIX 紧急维护响应示例（fault-injection 已在插件白名单）：

```yaml
plugins:
  fault-injection:
    abort:
      http_status: 503
      body: "service temporarily under maintenance"
```

调整 APISIX 路由后需按环境实际发布方式生效（Compose 重启 apisix；K8s 更新 ApisixRoute），
记录变更时间与恢复计划。

## 3. 回滚操作速查

```bash
# 无状态服务（K8s；完整列表见 docs/ops/runbooks/release-rollback.md §4.1）
kubectl -n ns-query rollout undo deploy/biz-service
kubectl -n ns-ai rollout undo deploy/ai-query
kubectl -n ns-push rollout undo deploy/notify deploy/ws-gateway
kubectl -n ns-realtime rollout undo deploy/hq-gateway deploy/market-worker
kubectl -n ns-web rollout undo deploy/web
kubectl -n ns-infra rollout undo deploy/blackbox-exporter

# 查看回滚状态
kubectl -n ns-push rollout status deploy/ws-gateway --timeout=180s
kubectl -n ns-push get pods -o wide

# Flink 作业回滚（Savepoint；详见 release-rollback.md §4.3）
flink stop -p s3://hq-flink-ckpt/<job>/savepoints/<release-tag> <job-id>
flink run -s s3://hq-flink-ckpt/<job>/savepoints/<release-tag> -d <prev-jar>

# Compose 环境
docker compose -f deploy/docker-compose.yml --profile obs restart prometheus grafana
```

回滚注意：

- **数据库迁移不回滚**：仅允许发布向前兼容迁移；如新代码写坏数据，回滚代码后需用备份/修复脚本处理数据。
- **Flink 从 Savepoint 恢复**前确认状态兼容与规则版本；不兼容时回滚到上一稳定 JAR + 对账补发。
- **WS 回滚**逐实例/滚动进行，确保槽位租约释放与客户端重连（terminationGracePeriodSeconds 60s）。
- **回滚后验证**：`/readyz`、核心 SLI、拨测 `probe_success`、关键日志无新报错、无积压继续增长。

## 4. 止损完成判定（恢复标准）

- 触发告警的 SLI 回到阈值内并持续 ≥30 分钟；
- 积压（Kafka lag、outbox、notify 重试/死信）不再增长且开始回落；
- 拨测（多地域登录/API/WS）全部成功；
- 无新增错误日志/JS 报错速率回落；
- 已记录操作与时间线，告知值班经理与相关 Owner；
- 非 trivial 事件启动复盘（`docs/ops/runbooks/postmortem-template.md`）。

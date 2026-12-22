# Spec：全栈深层漏洞清零、功能补全与设计模式重构（2 × 12 路并行 Swarm 版）

> **目标执行模型**：`DeepSeek-V4.1-Flash-1214`（Coordinator 分两批、每批 **12 个目录/模块隔离 Worker** 并行）
> **设计目标**：覆盖 2026-12 二次全栈深审发现的全部 **Critical / High 漏洞、运行时必现 Bug、功能断层与设计模式重构**，总计 **24 个严格零文件冲突切片**。

---

## 1. 硬红线（所有 24 个 Worker 必须遵守）

1. **严禁越界写文件**：每个 Worker 只允许改动本切片 `Owned Files` 白名单内的文件；需要跨切片配合的接口变更一律遵循**向后兼容新增法**（先在 Batch 1 新增兼容 API/Bean/注解，Batch 2 下游并行切换；严禁在 Batch 2 并行期内删除被同批兄弟切片引用的旧方法签名）。
2. **严禁手编 Digest 或跳过测试**：
   - Dockerfile 改 `FROM` 或新增 `flink.Dockerfile` 必须经 `docker buildx imagetools inspect` 获取真实 `@sha256:<64hex>`；若当前 Worker 环境无 Docker，严禁编造 hash，在汇报中标注交由 `b2-ci-release-docs` 宿主机执行 `verify-pins.sh --update`；
   - 严禁删除/弱化任何既有单测，所有新增修复必须补齐回归单测且 100% 绿灯。
3. **不改冻结契约**：不修改 Protobuf 已有字段编号与 Kafka Topic 名，不破坏既有对外 REST 正常响应结构。
4. **控输出省账单（适配 `DeepSeek-V4.1-Flash-1214`）**：
   - 每个 Worker **只读本文件 §1 和 `batch-1.md` / `batch-2.md` 中自己的单章**，严禁通读其他 23 个切片；
   - 最终汇报严格控制在 **8 行以内**（改动文件数 + 核心修复点 + 验收命令退出码）。

---

## 2. 两批 × 12 路并行拓扑（Batch 内 100% 零文件重叠）

```mermaid
flowchart TB
  subgraph B1["Batch 1：12 路并行（底座包 / 独立服务 / 流计算 / AI / 部署 / 前端包与管理台）"]
    direction LR
    W01["01 b1-go-pkgs-sec\nsecretx+resilience"]
    W02["02 b1-go-pkgs-obs\nkafkax+obs"]
    W03["03 b1-hq-gateway"]
    W04["04 b1-quote-push"]
    W05["05 b1-ws-gateway"]
    W06["06 b1-outbox-rum"]
    W07["07 b1-flink"]
    W08["08 b1-ai-query"]
    W09["09 b1-biz-core"]
    W10["10 b1-deploy-infra"]
    W11["11 b1-web-pkgs"]
    W12["12 b1-web-admin"]
  end

  G1{{"Gate 1 全量合入与四门禁验收"}}

  subgraph B2["Batch 2：12 路并行（下游 Go / biz 四子域 / PC 三切片 / H5 两切片 / CI 发版）"]
    direction LR
    W13["13 b2-notify"]
    W14["14 b2-ingest-worker"]
    W15["15 b2-biz-auth-privacy"]
    W16["16 b2-biz-commerce-admin"]
    W17["17 b2-biz-rules-openapi"]
    W18["18 b2-biz-radar-refactor"]
    W19["19 b2-pc-auth-account"]
    W20["20 b2-pc-screener-market"]
    W21["21 b2-pc-rules-hooks"]
    W22["22 b2-h5-auth-screener"]
    W23["23 b2-h5-tabs-parity"]
    W24["24 b2-ci-release-docs"]
  end

  G2{{"Gate 2 最终全量验收与归档"}}

  B1 --> G1 --> B2 --> G2
```

---

## 3. 24 个 Worker 切片与目录所有权总表

### Batch 1（12 路同时启动，详细任务见 [batch-1.md](./batch-1.md)）

| # | Worker 名 | 章节 | 严格 `Owned Files` 白名单 | 独立验收命令 |
|---|---|---|---|---|
| 01 | `b1-go-pkgs-sec` | §B1-01 | `packages/secretx/**`, `packages/resilience/**` | `go test -race ./packages/secretx/... ./packages/resilience/...` |
| 02 | `b1-go-pkgs-obs` | §B1-02 | `packages/kafkax/**`, `packages/obs/**` | `go test -race ./packages/kafkax/... ./packages/obs/...` |
| 03 | `b1-hq-gateway` | §B1-03 | `services/hq-gateway/**` | `go test -race ./services/hq-gateway/...` |
| 04 | `b1-quote-push` | §B1-04 | `services/quote-push/**` | `go test -race ./services/quote-push/...` |
| 05 | `b1-ws-gateway` | §B1-05 | `services/ws-gateway/**` | `go test -race ./services/ws-gateway/...` |
| 06 | `b1-outbox-rum` | §B1-06 | `services/outbox-publisher/**`, `services/rum-collector/**` | `go test -race ./services/outbox-publisher/... ./services/rum-collector/...` |
| 07 | `b1-flink` | §B1-07 | `services/flink/**` | `(cd services/flink && mvn -q test)` |
| 08 | `b1-ai-query` | §B1-08 | `services/ai-query/**` | `python3 -m pytest services/ai-query/app/tests -q` |
| 09 | `b1-biz-core` | §B1-09 | `services/biz-service/src/main/java/com/hqpush/biz/config/**`, `GlobalExceptionHandler.java`, `SafeUrlValidator.java`, `QuoteService.java`, `QuoteController.java`, `SymbolMetaMapper.java`, 及本切片对应单测 | `(cd services/biz-service && mvn -q test)` |
| 10 | `b1-deploy-infra` | §B1-10 | `deploy/docker/**`, `deploy/kafka-init.sh`, `scripts/topic-init.sh`, `deploy/docker-compose.yml`, `deploy/apisix/**`, `deploy/k8s/**`, `deploy/terraform/README.md` | YAML 校验 + `python3 scripts/security/check-k8s-hardening.py` |
| 11 | `b1-web-pkgs` | §B1-11 | `web/packages/**` | `(cd web && npm run check && npm run typecheck && npm test)` |
| 12 | `b1-web-admin` | §B1-12 | `web/apps/admin/**` | `(cd web && npm run check && npm run typecheck && npm run build:admin)` |

### Batch 2（Gate 1 绿灯后 12 路同时启动，详细任务见 [batch-2.md](./batch-2.md)）

| # | Worker 名 | 章节 | 严格 `Owned Files` 白名单 | 独立验收命令 |
|---|---|---|---|---|
| 13 | `b2-notify` | §B2-13 | `services/notify/**` | `go test -race ./services/notify/...` |
| 14 | `b2-ingest-worker` | §B2-14 | `services/ingest-worker/**` | `go test -race ./services/ingest-worker/...` |
| 15 | `b2-biz-auth-privacy` | §B2-15 | `biz-service`：`{Auth,Token,Privacy,AlertProxy,TurnstileCaptchaVerifier,JwtKeyRing}` + `{Auth,Me,Alerts}Controller` + 对应单测 | `(cd services/biz-service && mvn -q test)` |
| 16 | `b2-biz-commerce-admin` | §B2-16 | `biz-service`：`{Commerce,Admin,Kline,Retention}Service` + `VipCache` + `{UserVip,Audit}Mapper` + `{Commerce,Admin}Controller` + 对应单测 | `(cd services/biz-service && mvn -q test)` |
| 17 | `b2-biz-rules-openapi` | §B2-17 | `biz-service`：`{Rule,Subscribe,OpenApiVerifier,Developer,WebhookEndpoint,RuleConditionValidator}` + `{AlertRule,AlertRuleMapper,WebhookEndpointMapper}` + `{Rules,Subscribe,OpenApi,Developer,WebhookEndpoint}Controller` + 对应单测 | `(cd services/biz-service && mvn -q test)` |
| 18 | `b2-biz-radar-refactor` | §B2-18 | `biz-service`：`StrategyRadarService` + 新增 `application/radar/**` + `StrategyRadarMapper` + `RadarController` + 对应单测 | `(cd services/biz-service && mvn -q test)` |
| 19 | `b2-pc-auth-account` | §B2-19 | `web/apps/pc-web/src/{features/session,features/preferences,app/layout,app/router,shared/api}/**`, `web/apps/pc-web/src/rum.ts` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:pc)` |
| 20 | `b2-pc-screener-market` | §B2-20 | `web/apps/pc-web/src/features/{screener,market,chart}/**` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:pc)` |
| 21 | `b2-pc-rules-hooks` | §B2-21 | `web/apps/pc-web/src/features/{rules,hooks,alerts}/**` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:pc)` |
| 22 | `b2-h5-auth-screener` | §B2-22 | `web/apps/h5/src/features/{session,screener}/**`, `web/apps/h5/src/shared/api/**`, `web/apps/h5/src/rum.ts` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:h5)` |
| 23 | `b2-h5-tabs-parity` | §B2-23 | `web/apps/h5/src/app/{layout,router,pages}/**`, `web/apps/h5/src/features/{quotes,alerts,rules}/**` | `(cd web && npm run check && npm run typecheck && npm test && npm run build:h5)` |
| 24 | `b2-ci-release-docs` | §B2-24 | `.github/workflows/{ci,release}.yml`, `scripts/security/verify-pins.sh`, `docs/ops/security/supply-chain.md`, `docs/product/14-AI选股与Hooks订阅核心演进方案.md`, `CHANGELOG.md`, `docs/README.md` | `bash scripts/security/verify-pins.sh` + YAML 校验 |

---

## 4. Coordinator 门禁与派发提示词

### Gate 1（Batch 1 全部 12 路合入 `master` 后执行）& Gate 2（Batch 2 全部 12 路合入 `master` 后执行）
```bash
make check
python3 -m pytest services/ai-query/app/tests -q
(cd services/biz-service && mvn -q test)
(cd services/flink && mvn -q test)
make web-check && (cd web && npm run build)
bash scripts/security/verify-pins.sh
python3 scripts/security/check-k8s-hardening.py
```

> **Coordinator 合并提示**：Batch 2 中 `b2-biz-auth-privacy`、`b2-biz-commerce-admin`、`b2-biz-rules-openapi`、`b2-biz-radar-refactor` 4 路共享 `services/biz-service`，文件白名单 100% 互斥，按任意顺序 cherry-pick 无冲突；全部 12 路合入后再统一跑 Gate 2（确保跨切片联编、Spring 容器启动测试与前后端类型校验全绿）。

### 给 Coordinator 的直接派发提示词
> 请严格按 `docs/plans/archive/deep-hardening-2026-12/SPEC.md` 编排执行两批 × 12 路并行 Swarm（本计划已归档）：
> 1. 先以 `workspace: "share"` 一次性并行拉起 Batch 1 全部 12 个 Worker（`b1-go-pkgs-sec` ~ `b1-web-admin`），每个 Worker 只读 `SPEC.md` §1 和 `batch-1.md` 中自己的单章，严禁越界改文件，汇报限 8 行以内；
> 2. Batch 1 全部完成后逐一 cherry-pick 合入 `master` 并跑通 Gate 1（有任意单测/lint 失败立即在主干或定向修复直至全绿）；
> 3. Gate 1 全绿后，以 `workspace: "share"` 一次性并行拉起 Batch 2 全部 12 个 Worker（`b2-notify` ~ `b2-ci-release-docs`），每个 Worker 只读 `SPEC.md` §1 和 `batch-2.md` 中自己的单章；
> 4. Batch 2 全部完成后合入 `master`，跑通最终 Gate 2（含 `verify-pins.sh` 与 `check-k8s-hardening.py`），确认全绿后汇报汇总。

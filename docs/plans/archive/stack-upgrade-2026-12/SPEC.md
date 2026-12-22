# Spec：全栈运行时升级、OpenTelemetry 对齐与第三方漏洞清零（Swarm 并行版）

> **目标执行模型**：`DeepSeek-V4.1-Flash-1214`（Swarm Coordinator + 多 Worker 并行）
> **目标日期口径**：2026-12 最新稳定安全组合
> **设计原则**：零编造版本号/digest、零文件写冲突、零高危漏洞、严格兼容性优先

---

## 1. 硬红线（所有 Worker 必须遵守）

1. **严禁手编版本号或 SHA-256 Digest**：
   - 所有升级后的 Maven / PyPI / npm / Go 版本必须经过**实际拉取 + 编译 + 单测全绿**验证，禁止盲写仓库中不存在的版本；
   - **Dockerfile 铁律（防 tag/digest 错配）**：严禁只改 `FROM <image:new-tag>` 而沿用旧 tag 的 `@sha256:...`，也严禁写 `...` 占位符！只有在**同步通过 `docker buildx imagetools inspect <image:new-tag>` 获取真实 `@sha256:<64hex>`** 时才允许变更 `FROM` 行；若当前环境无 Docker 或离线，**保持原 `FROM` 行不动**，并在汇报中标注留给 Wave 2 宿主机统一更新与执行 `scripts/security/verify-pins.sh --update`。
   - **禁止离线盲改**：Wave 1/2 依赖拉取与漏洞审计需要访问外网（Maven Central / PyPI / npm / Go Proxy / Docker Registry），若发现环境无网络应立即回报 Coordinator，严禁在无网络下凭记忆改版本。
2. **严禁跳过测试或删弱断言**：升级主版本（尤其是 Spring Boot 4.1.x / Flink 2.3.x）时，必须通过真实 API 适配使**全部既有单测 100% 编译通过且绿灯**。
3. **严格遵守文件白名单**：每个 Worker 只允许修改本切片 `Owned Files` 内的文件；跨模块版本联动统一留给 Wave 2 收口 Worker 处理。
4. **控输出省账单（适配 `DeepSeek-V4.1-Flash-1214`）**：
   - 每个 Worker 只读本文件 §1–§2 和 `workers.md` 中**自己的单章**；
   - 最终汇报严格控制在 **10 行以内**（改动文件 + 实际升级前后版本表 + 验收命令/漏洞扫描结果摘要）。

---

## 2. 冻结的目标版本基准矩阵（兼容性优先）

| 领域 | 升级目标（2026-12 稳定安全线） | 关键兼容性约束 |
|---|---|---|
| **Java LTS** | 全栈统一 **Java 21 LTS**（Temurin 21） | `biz-service` 与 `flink` 的最大公约数，不再混用 17/21 |
| **Spring Boot (`biz-service`)** | **Spring Boot `4.1.x` 最新补丁** + **`mybatis-spring-boot-starter 4.1.0`** + **`jjwt 0.13.0`** | 摆脱已 EOL 的 `3.5.16`；**不盲目拉 4.2.x**（对齐 MyBatis 4.1.0 官方兼容线） |
| **Apache Flink (`services/flink`)** | **优先路线**：**Flink `2.3.x`** + `flink-connector-kafka 5.1.x-2.3` + `Jackson 2.23.1` + `Log4j 2.26.1`<br>**稳健回退（Plan B）**：`Flink 1.20.5` LTS + `flink-connector-kafka 3.4.0-1.20` + `Jackson 2.23.1` + `Log4j 2.26.1` | 优先尝试 2.3.x + Java 21；若本地/镜像源某 2.3 传递依赖解析受阻，自动降级执行 Plan B 并在汇报中明确标出所选路线 |
| **Go** | 保持 **`Go 1.27.4`** + `go.opentelemetry.io/otel v1.47.0` + 运行镜像 **`alpine:3.23`** | 摆脱已 EOL 的 `alpine:3.20`；以 `govulncheck ./...` 0 可达漏洞为门禁 |
| **Python (`services/ai-query`)** | **`python:3.13-slim`**（或最新 `3.12-slim`）+ `pip-audit` 0 CVE + 锁定传递依赖（含 Starlette 补丁） | 保持现有 91 个 pytest 全绿 |
| **Web (`web/`)** | 保持 **`Node 24 LTS`** + 统一三端 `react-router-dom ^7.18.7` + `npm audit --omit=dev --audit-level=high` 0 高危 | 保持 Biome + tsc + 69 Vitest + 三端 Build 全绿 |
| **OpenTelemetry & 观测栈** | `otel-collector-contrib:0.167.0` + `opentelemetry-javaagent:2.34.0` + `prometheus:v3.13.7`（LTS）+ `grafana:13.4.0` + `loki:3.7.11` + `tempo:3.1.2` + `alloy:v1.23.0` | 摆脱本月 EOL 的 Tempo 2.x 与落后 50 版的 OTel Collector `0.120.0` |
| **数据与边缘中间件** | `postgres:18-alpine`、`redis:8.2-alpine`、`apache/kafka:4.4.0`、`apache/apisix:3.21.0-debian`、`clickhouse/clickhouse-server:26.8`（LTS） | 避开已 EOL 的 Redis 8.0，补齐 APISIX/NGINX 安全补丁 |

---

## 3. Swarm 2-Wave 并行拓扑（零文件冲突）

```mermaid
flowchart LR
  subgraph Wave1["Wave 1: 四路独立并行升级 (workspace: share)"]
    U1A["u1-biz-spring4\nbiz-service 4.1.x + OTel Agent"]
    U1B["u1-flink-upgrade\nFlink 2.3(或1.20.5) + Java 21"]
    U1C["u1-py-web-go\nGo/Alpine3.23 + Py + Web 漏洞清零"]
    U1D["u1-infra-obs\nCompose/K8s 中间件 & OTel/观测栈"]
  end

  subgraph Wave2["Wave 2: 全栈收口与安全门禁转正"]
    U2["u2-security-gate-ci\n对齐 Flink 镜像 + 全量 Audit + Dependabot + CI 门禁 + README"]
  end

  U1A --> U2
  U1B --> U2
  U1C --> U2
  U1D --> U2
```

### Worker 切片与严格文件所有权表

| Wave | Worker 名 | 任务书章节 | 严格 `Owned Files` 白名单（禁止越界） | 必跑验收命令 |
|---|---|---|---|---|
| **Wave 1** | `u1-biz-spring4` | [workers.md](./workers.md) §U1-A | `services/biz-service/**`, `deploy/docker/biz.Dockerfile` | `(cd services/biz-service && mvn -q test)` + `osv-scanner` |
| **Wave 1** | `u1-flink-upgrade` | [workers.md](./workers.md) §U1-B | `services/flink/**` | `(cd services/flink && mvn -q test)` + `osv-scanner` |
| **Wave 1** | `u1-py-web-go` | [workers.md](./workers.md) §U1-C | `go.mod`, `go.sum`, `services/ai-query/**`, `web/**`, `deploy/docker/go.Dockerfile`, `deploy/docker/ai.Dockerfile` | `go test -race ./... && python3 -m pytest services/ai-query/app/tests -q && (cd web && npm run check && npm run typecheck && npm test && npm run build)` + 三栈审计 |
| **Wave 1** | `u1-infra-obs` | [workers.md](./workers.md) §U1-D | `deploy/docker-compose.yml`, `deploy/docker-compose.lite.yml`, `deploy/docker/web.Dockerfile`, `deploy/observability/**`, `deploy/k8s/40-stateful/**`, `deploy/k8s/50-edge/**`, `deploy/apisix/**` | YAML 校验 + `python3 scripts/security/check-k8s-hardening.py` + `kubectl kustomize`（若可用） |
| **Wave 2** | `u2-security-gate-ci` | [workers.md](./workers.md) §U2 | `deploy/docker-compose.yml`, `deploy/k8s/40-stateful/operators-cr.yaml`, `deploy/k8s/30-jobs/kline-reconcile.yaml`, `deploy/docker/*.Dockerfile`, `scripts/backup/Dockerfile`, `scripts/migrate/Dockerfile`, `deploy/status-page/Dockerfile`, `scripts/security/verify-pins.sh`, `.github/dependabot.yml`, `.github/workflows/ci.yml`, `.github/workflows/release.yml`, `docs/ops/security/supply-chain.md`, `README.md`, `docs/README.md` | 全量四门禁 + `make audit` + `scripts/security/verify-pins.sh` |

---

## 4. Coordinator 门禁与派发模板

- **Gate 1（Wave 1 全部合入后）**：
  ```bash
  make check
  python3 -m pytest services/ai-query/app/tests -q
  (cd services/biz-service && mvn -q test)
  (cd services/flink && mvn -q test)
  make web-check
  (cd web && npm run build)
  ```
- **Gate 2（Wave 2 合入后最终验收）**：
  - 上述 Gate 1 全部通过 **AND** `bash scripts/security/verify-pins.sh` 通过 **AND** `make audit`（`govulncheck` / `npm audit` / `pip-audit` / `osv-scanner`）无未登记 HIGH/CRITICAL 漏洞。

### 给 Coordinator 的直接派发提示词
> 请严格按 `docs/plans/archive/stack-upgrade-2026-12/SPEC.md`（已归档）编排执行：
> 1. 先以 `workspace: "share"` 并行启动 Wave 1 四个 Worker（`u1-biz-spring4`、`u1-flink-upgrade`、`u1-py-web-go`、`u1-infra-obs`），每个 Worker 只读 `SPEC.md` §1-§2 和 `workers.md` 中自己的单章，严禁修改白名单外文件，严禁编造版本号或 SHA-256 digest，最终汇报限 10 行以内；
> 2. Wave 1 全部完成后合入 `master` 并跑通 Gate 1（注意如 `u1-biz-spring4` 或 `u1-flink-upgrade` 遇到大版本迁移连续 2 轮编译失败，优先检查是否触发 Plan B 回退或热切强推理模型）；
> 3. Gate 1 全绿后启动 Wave 2 `u2-security-gate-ci` 完成全量安全扫描、Flink 镜像对齐、`verify-pins.sh --update`、Dependabot 与 CI 安全门禁收口，跑通 Gate 2 后结束。

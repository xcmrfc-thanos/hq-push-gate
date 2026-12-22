# 全栈升级与安全清零 —— 分 Worker 执行任务书

> **先读**：[SPEC.md](./SPEC.md) §1（硬红线）与 §2（目标版本基准矩阵）。
> 每个 Worker **只读自己的章节**，严禁修改 `Owned Files` 白名单外的文件。

---

## §U1-A：`u1-biz-spring4`（Spring Boot 4.1.x + MyBatis 4.1.0 + JJWT 0.13.0 + OTel Java Agent）

### Owned Files
- `services/biz-service/**`
- `deploy/docker/biz.Dockerfile`

### 执行步骤
1. **探测并锁定真实最新 `4.1.x` 补丁版本**：
   - 在联网环境先查 Maven Central 上 `org.springframework.boot:spring-boot-starter-parent` 最新的 `4.1.x` 正式版（如 `4.1.x`，禁止 SNAPSHOT/RC），确认 `org.mybatis.spring.boot:mybatis-spring-boot-starter:4.1.0` 和 `io.jsonwebtoken:jjwt-api:0.13.0` 可正常解析。
   - 修改 `services/biz-service/pom.xml`：
     - `<parent>` 版本从 `3.5.16` 升至最新 `4.1.x`；
     - `mybatis-spring-boot-starter` 从 `3.0.4` 升至 `4.1.0`；
     - `<jjwt.version>` 从 `0.12.6` 升至 `0.13.0`；
     - 保持 `<java.version>21</java.version>`。
2. **编译与适配 Spring Boot 4.x / Spring Framework 7 变更（重点防踩坑清单）**：
   - 运行 `cd services/biz-service && mvn test`，按真实编译/测试错误逐项适配：
     - **Jackson 3 vs Jackson 2 兼容（最高频坑）**：仓库 `services/biz-service/src/` 中有 15+ 处导入 `com.fasterxml.jackson.databind.*`，且 `jjwt-jackson:0.13.0` 亦依赖 Jackson 2（`com.fasterxml.jackson.*`）。Spring Boot 4.x 默认转向 Jackson 3（`tools.jackson.*`），请按 Spring Boot 4.1 官方兼容方案处理（优先引入/启用 Jackson 2 兼容模块或显式保留 `jackson-databind` 2.x 与 `jjwt-jackson` 兼容，**保持对外 JSON 字段、日期格式与错误信封 100% 不变**）；
     - **Web / Actuator 模块化重命名（实测必改点）**：
       - 核查 `spring-boot-starter-web` → `spring-boot-starter-webmvc`（按 Spring Boot 4.1 实际 starter 坐标）；
       - **必查 `services/biz-service/src/test/java/com/hqpush/biz/PrometheusEndpointTest.java:19-22`**：该测试显式反射 `Class.forName("org.springframework.boot.actuate.autoconfigure.metrics.export.prometheus.PrometheusMetricsExportAutoConfiguration")` 与 `PrometheusScrapeEndpoint`；Spring Boot 4.x 模块拆分后若自动配置包路径迁移（如 `org.springframework.boot.micrometer.metrics.autoconfigure.export.prometheus.*`），须同步更新为 4.1 真实类名并确保断言继续校验 Prometheus 自动配置与端点可加载，**严禁删除或弱化该测试**；
     - **测试与配置**：核查 `@MockitoBean` / `MockMvc` / `application.yml` 废弃属性迁移，确保全部单测 100% 绿灯；
     - **快速失败护栏**：若连续 2 轮编译修复仍遇到 `Spring Boot 4.1.x + mybatis-spring-boot-starter 4.1.0` 上游未解决的传递依赖阻塞，立即停止并向 Coordinator 汇报具体报错坐标，由 Coordinator 决定升级模型或调整路线，切勿死循环空转。
3. **升级 `deploy/docker/biz.Dockerfile` 挂载 OTel Java Agent `2.34.0`（遵守 `verify-pins.sh` 与 `.dockerignore` 约束）**：
   - **严禁新增未钉 digest 的 `FROM` stage**（`scripts/security/verify-pins.sh` 会阻断任何未钉 `@sha256:` 的外部 `FROM`），且注意根 `.dockerignore` 排除了 `**/target`（仅放行 `biz-service-1.0.0.jar`），**不要修改 `.dockerignore`（不在白名单内）**；
   - 保持单 stage `FROM eclipse-temurin:21-jre@sha256:...`（原 digest 不动，留待 Wave 2 统一刷新）；
   - 在 `USER 10001` **之前**通过 `ARG OTEL_AGENT_VERSION=2.34.0` 与 `ARG OTEL_AGENT_SHA256=<从 GitHub Release 实际校验得到的 64 位 SHA-256>`，使用 `curl -fsSL` 下载 `opentelemetry-javaagent.jar` 至 `/app/opentelemetry-javaagent.jar`，并执行 `echo "${OTEL_AGENT_SHA256}  /app/opentelemetry-javaagent.jar" | sha256sum -c -` 校验完整性与 `chmod 0444 /app/opentelemetry-javaagent.jar`（若无法联网核实真实 SHA-256，严禁捏造，留报 Coordinator）；
   - 设置默认环境变量 `ENV OTEL_SDK_DISABLED=true JAVA_TOOL_OPTIONS="-javaagent:/app/opentelemetry-javaagent.jar"`（本机无 Collector 时默认关闭导出不报错；K8s/Compose 注入 `OTEL_SDK_DISABLED=false` + `OTEL_EXPORTER_OTLP_ENDPOINT` 即自动生效）。
4. **漏洞扫描自检**：
   - 运行 `go run github.com/google/osv-scanner/v2/cmd/osv-scanner@v2.7.1 scan source -r services/biz-service`，若仍有可修复的 HIGH/CRITICAL 传递依赖，通过 `<dependencyManagement>` 升级到无漏洞补丁版。

### 验收命令
```bash
cd services/biz-service && mvn -q test
```

---

## §U1-B：`u1-flink-upgrade`（Flink 2.3.x + Java 21 LTS 升级，带 1.20.5 LTS 稳健回退）

### Owned Files
- `services/flink/**`

### 执行步骤
1. **探测目标版本与路线判定**：
   - **优先路线（Plan A：Flink 2.3.x + Java 21）**：探测 Maven Central 上 `org.apache.flink:flink-streaming-java` 最新 `2.3.x`（或 `2.2.x`）以及与之精确匹配的 `org.apache.flink:flink-connector-kafka`（如 `5.1.0-2.3` / 对应 `2.x` 连接器版本）是否均能完整下载解析。
   - **稳健回退（Plan B：Flink 1.20.5 LTS + Java 21）**：仅当 Plan A 存在不可达依赖或 `flink-metrics-prometheus`/连接器生态不兼容时切换 Plan B：保持 `flink.version=1.20.5`，升级 `kafka.connector.version=3.4.0-1.20`。
2. **统一升级 `services/flink/pom.xml`**：
   - `<maven.compiler.release>` 从 `17` 升级为 `21`（与 `biz-service` 及 `flink:*-java21` 镜像彻底统一）；
   - 升级 `jackson-databind` 与 `jackson-core` 至最新 2.x 稳定版（如 `2.23.1` 或 Maven Central 最新无 CVE 的 2.x 补丁），保持双版本严格对齐；
   - 升级 `log4j-slf4j2-impl`、`log4j-core`、`log4j-layout-template-json`（并显式对齐 `log4j-api`）至 `2.26.1`（或最新 2.x 安全补丁）；
   - 核查 `protobuf-java` 与 `protoc` 版本兼容最新安全补丁。
3. **适配 Flink 2.x 移除 API（如执行 Plan A，已提前排查完本仓全部 4 处移除点）**：
   - `services/flink/src/main/java/com/hqpush/flink/function/RuleMatchFunction.java`：
     - L13/44/51：`StateTtlConfig.newBuilder(Time.days(...))` → `StateTtlConfig.newBuilder(Duration.ofDays(...))`（移除已删除的 `org.apache.flink.api.common.time.Time`）；
     - L95：`public void open(Configuration parameters)` → `public void open(OpenContext openContext)`（`org.apache.flink.api.common.functions.OpenContext`）；
   - `services/flink/src/main/java/com/hqpush/flink/function/KlineWindowFunction.java`：
     - L60：`public void open(Configuration parameters)` → `public void open(OpenContext openContext)`；
   - `services/flink/src/main/java/com/hqpush/flink/serde/ProtoTypeSerializer.java`：
     - L222：`resolveSchemaCompatibility(TypeSerializer<T> newSerializer)` → Flink 2.x `resolveSchemaCompatibility(TypeSerializerSnapshot<T> oldSerializerSnapshot)`，并补充快照往返兼容性测试；
     - L292：删除 Flink 2.x 已移除的 `createSerializer(ExecutionConfig config)` 重载，保留 `createSerializer(SerializerConfig config)`；
   - `services/flink/src/main/java/com/hqpush/flink/job/TickRuleJob.java`（L41-42）& `KlineJob.java`（L35-36）：
     - `setExternalizedCheckpointCleanup(CheckpointConfig.ExternalizedCheckpointCleanup.RETAIN_ON_CANCELLATION)` → `setExternalizedCheckpointRetention(ExternalizedCheckpointRetention.RETAIN_ON_CANCELLATION)`（`org.apache.flink.configuration.ExternalizedCheckpointRetention`）；
   - 顺手修正 `services/flink/pom.xml:110` 过时注释（`../proto` → `../../proto`），并核查全部 Job 与单测零警告编译通过。
4. **漏洞扫描自检**：
   - 运行 `go run github.com/google/osv-scanner/v2/cmd/osv-scanner@v2.7.1 scan source -r services/flink`，排查并修清所有可修 HIGH/CRITICAL 依赖。
   - **务必在 10 行汇报中明确写清**：本次落地的 Flink 版本是 **Plan A (`2.3.x`)** 还是 **Plan B (`1.20.5`)**，供 Wave 2 同步 Compose/K8s 镜像！

### 验收命令
```bash
cd services/flink && mvn -q test
```

---

## §U1-C：`u1-py-web-go`（Go/Alpine 3.23 + Python + Web 依赖安全加固与漏洞清零）

### Owned Files
- `go.mod`、`go.sum`
- `services/ai-query/**`
- `web/**`
- `deploy/docker/go.Dockerfile`
- `deploy/docker/ai.Dockerfile`

### 执行步骤
1. **Go 依赖与运行时镜像（摆脱已 EOL 的 `alpine:3.20`）**：
   - 保持 `go 1.27.4` 与 `go.opentelemetry.io/otel v1.47.0`；
   - 运行 `go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...`：若发现任何可达漏洞，精准 `go get <pkg>@<fixed-ver>` 并执行 `go mod tidy`；
   - 更新 `deploy/docker/go.Dockerfile`：将 `FROM alpine:3.20@sha256:...` 升级为 `FROM alpine:3.23@sha256:<真实 digest>`（**仅当当前环境可通过 `docker buildx imagetools inspect alpine:3.23` 获取真实 64 位 digest 时才改**；若无 Docker，**保持原 `alpine:3.20@sha256:...` 不动**并在汇报标注留给 Wave 2 统一切换与刷 digest，严禁只改 tag 留旧 digest 或写 `...` 占位符！）。
2. **Python (`services/ai-query`) 安全补丁与锁定**：
   - 运行 `pip-audit -r services/ai-query/requirements.txt`（或 `uvx pip-audit`），升级全部存在已知 CVE 的直接或传递依赖（特别是 `starlette` 需修复 `CVE-2026-48710`、`cryptography` / `httpx` / `urllib3` / `fastapi` / `pydantic` 保持最新无漏洞补丁）；注意 `.github/workflows/ci.yml` 中 `python` Job 已把 `pip-audit` 设为硬门禁，必须达到 **0 漏洞**；
   - 在 `services/ai-query/requirements.txt` 保持清晰顶层约束（若有传递安全下界如 `starlette>=...` 显式钉入），确保 `python3 -m pytest services/ai-query/app/tests -q` 全部通过；
   - 检查 `deploy/docker/ai.Dockerfile`：同理，仅在可通过 Docker 解析真实 `python:3.13-slim@sha256:<真实 digest>` 且 pytest 兼容时切换为 `3.13-slim`；否则保持 `python:3.12-slim@sha256:...` 不动，并在汇报中明确标明 `ai-query` 落地 Python 版本（`3.12` 或 `3.13`），供 Wave 2 对齐 CI 与 `kline-reconcile.yaml`。
3. **Web (`web/`) 版本对齐与漏洞清零**：
   - 将 `web/apps/pc-web/package.json` 与 `web/apps/h5/package.json` 中的 `"react-router-dom": "^7.5.0"` 统一对齐为 `"^7.18.7"`（与 `web/apps/admin/package.json` 一致）；
   - 在 `web/` 目录下执行 `npm install --no-audit --no-fund` 刷新 `web/package-lock.json`（确认 `npm ci` 可干净重放，不触碰 `web/biome.json` 等无关文件）；
   - 执行 `cd web && npm audit --omit=dev --audit-level=high`：对检出的高危/严重生产漏洞通过升级或 `overrides` 清零；
   - 运行全套 Web 验证：`cd web && npm run check && npm run typecheck && npm test && npm run build`。

### 验收命令
```bash
go mod tidy -diff && go vet ./... && go test -race ./...
python3 -m pytest services/ai-query/app/tests -q
cd web && npm run check && npm run typecheck && npm test && npm run build
```

---

## §U1-D：`u1-infra-obs`（中间件 & 可观测栈镜像升级与配置兼容适配）

### Owned Files
- `deploy/docker-compose.yml`
- `deploy/docker-compose.lite.yml`
- `deploy/docker/web.Dockerfile`
- `deploy/observability/**`
- `deploy/k8s/40-stateful/**`
- `deploy/k8s/50-edge/**`
- `deploy/apisix/**`

### 执行步骤
1. **升级中间件与观测栈镜像版本**（同步 `deploy/docker-compose.yml`、`deploy/docker-compose.lite.yml` 及 `deploy/k8s/40-stateful/*.yaml`、`deploy/k8s/50-edge/*.yaml` 中对应镜像，**本切片暂不修改 Flink 镜像/版本字段，留待 Wave 2 按 `u1-flink-upgrade` 实际结果对齐**）：
   - `redis:8-alpine` → **`redis:8.2-alpine`**（同步 `docker-compose.yml`、`docker-compose.lite.yml`、`deploy/k8s/40-stateful/operators-cr.yaml`）；
   - `apache/kafka:4.1.0` → **`apache/kafka:4.4.0`**（注意 `docker-compose.yml` 中 **`kafka` 与 `kafka-init` 两处**都要同步；K8s `deploy/k8s/40-stateful/operators-cr.yaml` 中为 Strimzi 字段 `version: 4.1.0` / `metadataVersion: 4.1`，需一并核对更新为 `4.4.0` / `4.4`）；
   - `apache/apisix:3.13.0-debian` → **`apache/apisix:3.21.0-debian`**；
   - `clickhouse/clickhouse-server:26.3` → **`clickhouse/clickhouse-server:26.8`**（LTS，同步 `docker-compose.yml`、`docker-compose.lite.yml`、`deploy/k8s/40-stateful/operators-cr.yaml`）；
   - `otel/opentelemetry-collector-contrib:0.120.0` → **`otel/opentelemetry-collector-contrib:0.167.0`**（同步 `docker-compose.yml` 与 `deploy/k8s/40-stateful/otel-tempo.yaml`）；
   - `grafana/tempo:2.6.1` → **`grafana/tempo:3.1.2`**（同步 `docker-compose.yml` 与 `deploy/k8s/40-stateful/otel-tempo.yaml`）；
   - `grafana/grafana:11.6.0` → **`grafana/grafana:13.4.0`**（同步 `docker-compose.yml` 与 `deploy/k8s/40-stateful/observability-grafana.yaml`）；
   - `grafana/loki:3.4.2` → **`grafana/loki:3.7.11`**（同步 `docker-compose.yml` 与 `deploy/k8s/40-stateful/observability-loki.yaml`）；
   - `grafana/alloy:v1.7.5` → **`grafana/alloy:v1.23.0`**（同步 `docker-compose.yml` 与 `deploy/k8s/40-stateful/observability-alloy.yaml`）；
   - `prom/prometheus:v3.4.0` → **`prom/prometheus:v3.13.7`**（LTS）；
   - 核查 `prom/alertmanager`、`prom/node-exporter`、`prom/blackbox-exporter`、`danielqsj/kafka-exporter` 如有更安全稳定小版本一并更新。
2. **逐项核查配置兼容性（防止大版本升级后容器起不来，且 Compose 与 K8s ConfigMap 必须同步！）**：
   - `deploy/observability/tempo/tempo.yml` 与 `deploy/k8s/40-stateful/otel-tempo.yaml`（内嵌 `tempo.yml` ConfigMap）：对照 Tempo 3.1 核查 `compactor.compaction.block_retention`、`storage.trace.backend: local`、`distributor.receivers.otlp` 均无移除/废弃字段（当前配置极简，无需过度改动）；
   - `deploy/observability/otel-collector/config.yaml` 与 `deploy/k8s/40-stateful/otel-tempo.yaml`（内嵌 `config.yaml` ConfigMap）：当前已仅含 `otlp` / `memory_limiter` / `batch` / `health_check`（无已废弃 `logging` exporter），仅核查 OTel Collector `0.167.0` 下 `otlp/tempo` 与 `health_check` 写法兼容即可；
   - `deploy/observability/loki/loki.yml`（当前 `schema: v13` + `tsdb`）与 `deploy/k8s/40-stateful/observability-loki.yaml`、`deploy/observability/alloy/config.alloy` 与 `observability-alloy.yaml`：确认与 Loki 3.7 / Alloy 1.23 兼容；
   - `deploy/apisix/apisix.yaml` & `deploy/k8s/50-edge/apisix-routes.yaml`：确认插件配置与 APISIX 3.21 兼容。
3. **检查 `deploy/docker/web.Dockerfile`**：确认 `node:24-alpine` 与 `caddy:2-alpine` 语法合规，digest 刷新统一由 Wave 2 `verify-pins.sh --update` 处理。

### 验收命令
```bash
python3 scripts/security/check-k8s-hardening.py
python3 -c "import yaml, glob; [list(yaml.safe_load_all(open(f))) for f in ['deploy/docker-compose.yml','deploy/docker-compose.lite.yml','deploy/apisix/apisix.yaml'] + glob.glob('deploy/k8s/40-stateful/*.yaml') + glob.glob('deploy/k8s/50-edge/*.yaml')]; print('ALL DEPLOY YAML OK')"
```

---

## §U2：`u2-security-gate-ci`（Wave 2 收口：Flink 镜像对齐 + Digest 刷新 + 全量漏洞审计 + Dependabot + CI 转正）

> **执行时机**：仅在 Wave 1 四个 Worker 全部合入 `master` 且 Gate 1 全绿后启动。

### Owned Files
- `deploy/docker-compose.yml`
- `deploy/k8s/40-stateful/operators-cr.yaml`
- `deploy/k8s/30-jobs/kline-reconcile.yaml`
- `deploy/docker/*.Dockerfile`、`scripts/backup/Dockerfile`、`scripts/migrate/Dockerfile`、`deploy/status-page/Dockerfile`（仅用于 tag 对齐 + `verify-pins.sh --update` 刷新真实 digest）
- `scripts/security/verify-pins.sh`
- 新建：`.github/dependabot.yml`
- `.github/workflows/ci.yml`、`.github/workflows/release.yml`
- `docs/ops/security/supply-chain.md`
- `README.md`、`docs/README.md`

### 执行步骤
1. **对齐 Flink 镜像与 K8s CR 版本字段（防踩坑！）**：
   - 查 `services/flink/pom.xml` 的 `<flink.version>`：
     - `deploy/docker-compose.yml` 中 `flink-jobmanager` 与 `flink-taskmanager` 两处 `image:` 对齐为 `flink:2.3-java21`（Plan A）或保持 `flink:1.20-java21`（Plan B）；
     - `deploy/k8s/40-stateful/operators-cr.yaml` 中 `tick-rule-job` 与 `kline-job` 两个 `FlinkDeployment` 的 **`flinkVersion:`** 字段对齐为 `v2_3`（Plan A）或保持 `v1_20`（Plan B）；**严禁把其中的 `image: ghcr.io/hqpush/flink-jobs:0.1.0` 替换成官方 `flink:*` 镜像**（该自定义镜像内置 `local:///opt/flink/usrlib/flink-rules-1.0.0.jar`！）。
2. **补齐全仓 Dockerfile digest 纳管并刷新真实 Digest**：
   - 升级 `scripts/security/verify-pins.sh`：
     - 将扫描列表从仅 `deploy/docker/*.Dockerfile` 扩展为全仓 7 个生产 Dockerfile（新增 `scripts/backup/Dockerfile`、`scripts/migrate/Dockerfile`、`deploy/status-page/Dockerfile`）；
     - 顺手修正报错提示中的过时文档路径（`docs/ops/supply-chain.md` → `docs/ops/security/supply-chain.md`）。
   - 若本机有 Docker + 网络：先将 `deploy/docker/go.Dockerfile` 中若未更新的 `alpine:3.20` 切换为 `alpine:3.23`（及若 `u1-py-web-go` 决定升 `3.13` 则同步 `ai.Dockerfile`），随即运行 `bash scripts/security/verify-pins.sh --update && bash scripts/security/verify-pins.sh` 一次性写入全仓 7 个 Dockerfile 的真实 digest；
   - 若无 Docker：严禁改任何 Dockerfile 的 `FROM` tag，仅运行 `bash scripts/security/verify-pins.sh` 确保现有 7 个 Dockerfile 格式全绿并在汇报注明。
3. **新增 `.github/dependabot.yml`**：
   - 按周（`interval: "weekly"`）自动监测并提安全补丁 PR，覆盖全栈 7 个清单：
     - `gomod`（`/`）
     - `maven`（`/services/biz-service`）
     - `maven`（`/services/flink`）
     - `pip`（`/services/ai-query`）
     - `npm`（`/web`）
     - `docker`（`/deploy/docker`）
     - `github-actions`（`/`）
4. **执行全量安全漏洞审计 & 收紧 CI / Release 门禁**：
   - 同步 `.github/workflows/ci.yml` 与 `.github/workflows/release.yml`：
     - 更新 `ci.yml` `java` Job 注释（`# biz 与 flink 统一 Java 21 LTS`）；
     - 按 `u1-py-web-go` 实际落地的 Python 版本（`3.12` 或 `3.13`），同步 `ci.yml`、`release.yml` 中的 `python-version` 与 `deploy/k8s/30-jobs/kline-reconcile.yaml` 中的 `image: python:*-slim`；
   - 依次执行 `make audit-go`、`make audit-web`、`make audit-py`、`make audit-java`；
   - 若 4 项均为 0 HIGH/CRITICAL 漏洞，将 `.github/workflows/ci.yml` 中 `security` Job 的 `continue-on-error: true` 删除（正式转为阻断合并门禁），并同步更新 `docs/ops/security/supply-chain.md`；
   - 若仍有上游尚无补丁的传递漏洞，则保留 `continue-on-error: true`，并在 `docs/ops/security/supply-chain.md` 记录具体 CVE 编号、影响评估与解阻条件。
5. **同步 `README.md` 版本徽章与前置要求表**（如 Java 统一 21、Flink/Python 版本对齐实际落地版本），并执行最终 Gate 2 全量验收。

### 最终验收命令（Gate 2）
```bash
make check
bash scripts/security/verify-pins.sh
python3 scripts/security/check-k8s-hardening.py
python3 -m pytest services/ai-query/app/tests -q
(cd services/biz-service && mvn -q test)
(cd services/flink && mvn -q test)
make web-check && (cd web && npm run build)
```

# 供应链安全：基础镜像 digest、Trivy 扫描、SBOM 与 cosign 签名

本文档对应 `docs/13` §四「镜像与供应链」缺口收口，覆盖全仓 8 个生产 Dockerfile、`scripts/security/`、GitHub Actions 流水线。

## 1. 基础镜像不可变 digest pin

全仓 8 个生产 Dockerfile 中所有外部基础镜像均钉到 `image:tag@sha256:<64hex>`（multi-arch manifest index digest，经 `docker buildx imagetools inspect` 由 `verify-pins.sh --update` 刷新）：

| Dockerfile | 基础镜像 | Digest |
|---|---|---|
| `deploy/docker/ai.Dockerfile` | `python:3.13-slim` | `sha256:608ead88b4be5e5f73e861b3fc7cc07076c9565a907051140a252e4d7be36534` |
| `deploy/docker/biz.Dockerfile` | `eclipse-temurin:21-jre` | `sha256:29a28010cbba870b62ada5c495c258393aef8476c9ba886059de4901024bbd6b` |
| `deploy/docker/flink.Dockerfile` | `flink:2.3-java21` | `sha256:62722dcb41153c6bc260e434dbe642ac05195734eef889963018f0ed39c27adf` |
| `deploy/docker/go.Dockerfile` (build) | `golang:1.27-alpine` | `sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa` |
| `deploy/docker/go.Dockerfile` (runtime) | `alpine:3.23` | `sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2` |
| `deploy/docker/web.Dockerfile` (deps/build) | `node:24-alpine` | `sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f` |
| `deploy/docker/web.Dockerfile` (runtime) | `caddy:2-alpine` | `sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0` |
| `scripts/backup/Dockerfile` | `postgres:18-alpine` | `sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5` |
| `scripts/migrate/Dockerfile` | `postgres:18-alpine` | `sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5` |
| `deploy/status-page/Dockerfile` | `caddy:2-alpine` | `sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0` |

### 校验与更新

```bash
# 只校验（CI 硬门禁；任何未钉 digest 的 FROM 都会失败）
bash scripts/security/verify-pins.sh

# 联网刷新 digest（需要 docker buildx + 可访问 Docker Hub；更新后提交 diff）
bash scripts/security/verify-pins.sh --update
```

`verify-pins.sh` 扫描全部 8 个生产 Dockerfile（`deploy/docker/*.Dockerfile` + `scripts/backup/Dockerfile` + `scripts/migrate/Dockerfile` + `deploy/status-page/Dockerfile`），自动跳过 Dockerfile 内部 stage 引用（如 `FROM deps AS builder`），只校验外部基础镜像。网络不可用或镜像名错误时脚本 fail-safe 退出并报错，不会静默放行。

## 2. 本地扫描与 SBOM 脚本

### `scripts/security/scan.sh`（Trivy）

```bash
# 扫描当前仓库文件系统（漏洞 + 密钥），默认非阻断
scripts/security/scan.sh --fs . --severity HIGH,CRITICAL --format table --output artifacts/trivy-fs.txt

# 扫描镜像；需要阻断时 --exit-code 1
scripts/security/scan.sh --image ghcr.io/hqpush/hq-gateway:v0.2.0-abc1234 \
  --severity HIGH,CRITICAL --exit-code 1 --format sarif --output artifacts/trivy-image.sarif
```

- 参数：`--image IMAGE` 或 `--fs PATH`（默认 `.`）、`--severity`（默认 `HIGH,CRITICAL`）、`--format table|json|sarif`、`--output FILE`、`--exit-code N`（默认 `0`）、`--ignore-unfixed`（默认开启，可 `--include-unfixed` 关闭）。
- 工具缺失时退出码 `127` 并打印固定版本 `TRIVY_VERSION` 安装提示；可用 `TRIVY_BIN` 覆盖二进制路径。

### `scripts/security/sbom.sh`（Syft / CycloneDX）

```bash
# 仓库 SBOM（默认 --dir . --format cyclonedx-json，输出 stdout）
scripts/security/sbom.sh --dir . --format cyclonedx-json --output artifacts/sbom-repo.cdx.json

# 镜像 SBOM（优先 syft；缺失时回退 trivy）
scripts/security/sbom.sh --image ghcr.io/hqpush/hq-gateway:v0.2.0-abc1234 \
  --format cyclonedx-json --output artifacts/sbom-hq-gateway.cdx.json
```

- 支持 `cyclonedx-json` 与 `spdx-json`；`SYFT_BIN` / `TRIVY_BIN` 可覆盖二进制路径；两者均缺失时退出码 `127` 并打印固定版本 `SYFT_VERSION` 安装提示。

## 3. 流水线接入

### GitHub Actions

- `.github/workflows/ci.yml` 的 `security` 任务（`govulncheck` / `npm audit` / `pip-audit` / `osv-scanner`）已移除 `continue-on-error`，转为阻断合并门禁（Go / Web / Python / Java 四项审计均为 0 HIGH/CRITICAL）。
- `.github/workflows/ci.yml` 的 `supply-chain` 任务：`verify-pins.sh` 硬门禁 + Trivy `fs` 扫描（`vuln,secret`，HIGH/CRITICAL，`continue-on-error` 非阻断）+ 仓库 CycloneDX SBOM 上传 artifact。
- `.github/dependabot.yml`（新建）按周自动监测并提安全补丁 PR，覆盖 7 个生态清单：`gomod`（`/`）、`maven`（`/services/biz-service`、`/services/flink`）、`pip`（`/services/ai-query`）、`npm`（`/web`）、`docker`（`/deploy/docker`）、`github-actions`（`/`）。
- `.github/workflows/release.yml` 在 `build-images` 矩阵中每个镜像构建推送后：Trivy 镜像扫描（HIGH/CRITICAL，非阻断）→ Syft 生成 CycloneDX SBOM 并上传 artifact → `cosign sign --yes <image>@<digest>` 与 `cosign attest --type cyclonedx`。workflow 已声明 `permissions.id-token: write` 以支持 keyless OIDC 签名。
- 基线漏洞清零后，将 Trivy 步骤的 `exit-code` 改为 `"1"` 并移除 `continue-on-error` 即可升级为阻断门禁（同步更新本文件）。

## 4. 验证签名与 SBOM

```bash
# 验证 keyless 签名（GitHub OIDC 签发）
cosign verify ghcr.io/<owner>/hq-gateway@<digest> \
  --certificate-identity-regexp 'https://github.com/<owner>/<repo>/.github/workflows/release.yml@refs/tags/v.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# 查看 SBOM attestation
cosign verify-attestation --type cyclonedx ghcr.io/<owner>/hq-gateway@<digest> \
  --certificate-identity-regexp 'https://github.com/<owner>/<repo>/.github/workflows/release.yml@refs/tags/v.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# 本地检查 SBOM 组件数量（示例）
jq '.components | length' artifacts/sbom-repo.cdx.json
```

## 4.1 新增工具镜像（@infra 交叉依赖）

发布/CI 矩阵已扩展为 14 个镜像：10 个业务服务（含 `flink-jobs`：`deploy/docker/flink.Dockerfile`，构建前先执行 `services/flink` `mvn -q -DskipTests package`）+ `db-backup`（`scripts/backup/Dockerfile`）、`db-migrate`（`scripts/migrate/Dockerfile`）、`status-page`（`deploy/status-page/Dockerfile`）+ `rum-collector`（`deploy/docker/go.Dockerfile`，`CMD_PATH=services/rum-collector/cmd/rum-collector`），自动纳入 Trivy 扫描、Syft SBOM 与 cosign 签名；staging/prod overlay 也同步覆盖这 4 个镜像的不可变 tag。

> 工具镜像与 `flink.Dockerfile`（`scripts/backup/Dockerfile`、`scripts/migrate/Dockerfile`、`deploy/status-page/Dockerfile`、`deploy/docker/flink.Dockerfile`）的基础镜像 `postgres:18-alpine` / `caddy:2-alpine` / `flink:2.3-java21` 已钉不可变 digest，并已纳入 `verify-pins.sh` 全仓 8 个生产 Dockerfile 校验范围。

## 5. 本地自检清单

```bash
bash -n scripts/security/verify-pins.sh scripts/security/scan.sh scripts/security/sbom.sh
bash scripts/security/verify-pins.sh
python3 -c 'import yaml,glob; [yaml.safe_load(open(f)) for f in glob.glob(".github/workflows/*.yml")]'
# Dockerfile 语法/构建图检查（需要 Docker + 网络拉取基础镜像；biz 需先 mvn package 生成 JAR）
docker buildx build --check -f deploy/docker/ai.Dockerfile .
docker buildx build --check -f deploy/docker/go.Dockerfile --build-arg CMD_PATH=services/hq-gateway/cmd/hq-gateway .
docker buildx build --check -f deploy/docker/web.Dockerfile .
```

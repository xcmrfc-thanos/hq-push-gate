# 供应链安全：基础镜像 digest、Trivy 扫描、SBOM 与 cosign 签名

本文档覆盖全仓 **8 个生产 Dockerfile**、**14 镜像发布矩阵**、`scripts/security/` 与 GitHub Actions 供应链门禁。

## 1. 基础镜像不可变 digest pin

所有生产 Dockerfile 外部基础镜像均钉到 `image:tag@sha256:<64hex>`（multi-arch manifest index digest）：

| Dockerfile | 基础镜像 | Digest |
|---|---|---|
| `deploy/docker/ai.Dockerfile` | `python:3.13-slim` | `sha256:608ead88b4be5e5f73e861b3fc7cc07076c9565a907051140a252e4d7be36534` |
| `deploy/docker/biz.Dockerfile` | `eclipse-temurin:21-jre` | `sha256:29a28010cbba870b62ada5c495c258393aef8476c9ba886059de4901024bbd6b` |
| `deploy/docker/flink.Dockerfile` | `flink:2.3-java21` | `sha256:62722dcb41153c6bc260e434dbe642ac05195734eef889963018f0ed39c27adf` |
| `deploy/docker/go.Dockerfile` (build) | `golang:1.27-alpine` | `sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa` |
| `deploy/docker/go.Dockerfile` (runtime) | `alpine:3.23` | `sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2` |
| `deploy/docker/web.Dockerfile` (deps/build) | `node:24-alpine` | `sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f` |
| `deploy/docker/web.Dockerfile` (runtime) | `caddy:2-alpine` | `sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0` |
| `deploy/status-page/Dockerfile` | `caddy:2-alpine` | `sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0` |
| `scripts/backup/Dockerfile` | `postgres:18-alpine` | `sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5` |
| `scripts/migrate/Dockerfile` | `postgres:18-alpine` | `sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5` |

```bash
# 只校验（CI 硬门禁；任何未钉 digest 的 FROM 都会失败）
bash scripts/security/verify-pins.sh

# 联网刷新 digest（需 docker buildx）
bash scripts/security/verify-pins.sh --update
```

## 2. 本地扫描与 SBOM 脚本

```bash
# Trivy 文件系统/镜像扫描（vuln + secret）
scripts/security/scan.sh --fs . --severity HIGH,CRITICAL --format table --output artifacts/trivy-fs.txt
scripts/security/scan.sh --image ghcr.io/hqpush/hq-gateway:v1.0.0-abc1234 \
  --severity CRITICAL --exit-code 1 --format sarif --output artifacts/trivy-image.sarif

# Syft CycloneDX SBOM（镜像缺失 syft 时回退 trivy）
scripts/security/sbom.sh --dir . --format cyclonedx-json --output artifacts/sbom-repo.cdx.json
scripts/security/sbom.sh --image ghcr.io/hqpush/hq-gateway:v1.0.0-abc1234 \
  --format cyclonedx-json --output artifacts/sbom-hq-gateway.cdx.json
```

## 3. GitHub Actions 流水线与 14 镜像矩阵

- **CI（`.github/workflows/ci.yml`）**：`security` 作业阻断审计（`govulncheck` / `npm audit` / `pip-audit` / `osv-scanner`）；`supply-chain` 作业执行 `verify-pins.sh` 硬门禁、Trivy 扫描（`CRITICAL` 阻断）与仓库 CycloneDX SBOM 上传。
- **Dependabot（`.github/dependabot.yml`）**：定期更新 `gomod`、`maven`（`rule-core` / `biz-service` / `flink`）、`pip`、`npm`、`docker`（`/deploy/docker` 等目录）与 `github-actions`。
- **Release（`.github/workflows/release.yml`）**：构建并推送 **14 个不可变镜像**：
  - 10 个核心服务镜像：`hq-gateway`、`quote-push`、`notify`、`ws-gateway`、`ingest-worker`、`outbox-publisher`、`ai-query`、`web`、`biz-service`、`flink-jobs`
  - 4 个平台与工具镜像：`rum-collector`、`db-backup`、`db-migrate`、`status-page`
  推送后逐镜像执行 Trivy 扫描（`CRITICAL` 阻断）、Syft CycloneDX SBOM 上传与 cosign keyless OIDC 签名和 attestation。

## 4. 验证签名与自检

```bash
cosign verify ghcr.io/<owner>/hq-gateway@<digest> \
  --certificate-identity-regexp 'https://github.com/<owner>/<repo>/.github/workflows/release.yml@refs/tags/v.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

cosign verify-attestation --type cyclonedx ghcr.io/<owner>/hq-gateway@<digest> \
  --certificate-identity-regexp 'https://github.com/<owner>/<repo>/.github/workflows/release.yml@refs/tags/v.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

bash -n scripts/security/verify-pins.sh scripts/security/scan.sh scripts/security/sbom.sh
bash scripts/security/verify-pins.sh
```

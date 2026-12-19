# 供应链安全：基础镜像 digest、Trivy 扫描、SBOM 与 cosign 签名

本文档对应 `docs/13` §四「镜像与供应链」缺口收口，覆盖 `deploy/docker/*.Dockerfile`、`scripts/security/`、GitHub/Gitee 流水线。

## 1. 基础镜像不可变 digest pin

`deploy/docker/*.Dockerfile` 中所有外部基础镜像均钉到 `image:tag@sha256:<64hex>`（multi-arch manifest index digest，2026-12-19 从 Docker Hub 解析）：

| Dockerfile | 基础镜像 | Digest |
|---|---|---|
| `ai.Dockerfile` | `python:3.12-slim` | `sha256:0f59c3b79279cf86522808185036a94dea807d1588f3c954763aeb2b380e15d6` |
| `biz.Dockerfile` | `eclipse-temurin:21-jre` | `sha256:29a28010cbba870b62ada5c495c258393aef8476c9ba886059de4901024bbd6b` |
| `go.Dockerfile` (build) | `golang:1.27-alpine` | `sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa` |
| `go.Dockerfile` (runtime) | `alpine:3.20` | `sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc` |
| `web.Dockerfile` (deps/build) | `node:24-alpine` | `sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f` |
| `web.Dockerfile` (runtime) | `caddy:2-alpine` | `sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0` |

### 校验与更新

```bash
# 只校验（CI 硬门禁；任何未钉 digest 的 FROM 都会失败）
bash scripts/security/verify-pins.sh

# 联网刷新 digest（需要 docker buildx + 可访问 Docker Hub；更新后提交 diff）
bash scripts/security/verify-pins.sh --update
```

`verify-pins.sh` 自动跳过 Dockerfile 内部 stage 引用（如 `FROM deps AS builder`），只校验外部基础镜像。网络不可用或镜像名错误时脚本 fail-safe 退出并报错，不会静默放行。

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

- `.github/workflows/ci.yml` 新增 `supply-chain` 任务：`verify-pins.sh` 硬门禁 + Trivy `fs` 扫描（`vuln,secret`，HIGH/CRITICAL，`continue-on-error` 非阻断）+ 仓库 CycloneDX SBOM 上传 artifact。
- `.github/workflows/release.yml` 在 `build-images` 矩阵中每个镜像构建推送后：Trivy 镜像扫描（HIGH/CRITICAL，非阻断）→ Syft 生成 CycloneDX SBOM 并上传 artifact → `cosign sign --yes <image>@<digest>` 与 `cosign attest --type cyclonedx`。workflow 已声明 `permissions.id-token: write` 以支持 keyless OIDC 签名。
- 基线漏洞清零后，将 Trivy 步骤的 `exit-code` 改为 `"1"` 并移除 `continue-on-error` 即可升级为阻断门禁（同步更新本文件）。

### Gitee Go

- `.gitee/workflows/ci.yml` 新增 `supply-chain` 阶段：`verify-pins.sh` + `scan.sh --fs . --exit-code 0` + `sbom.sh --dir .`，产物写入 `artifacts/`。
- `.gitee/workflows/cd.yml` 在每个镜像推送后调用 `scan.sh --image`、`sbom.sh --image` 与 `cosign sign`；Runner 需预装 trivy/syft/cosign（见 `docs/ops/cd.md` §4）。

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

发布/CI 矩阵已扩展为 13 个镜像：9 个业务服务 + `db-backup`（`scripts/backup/Dockerfile`）、`db-migrate`（`scripts/migrate/Dockerfile`）、`status-page`（`deploy/status-page/Dockerfile`）+ `rum-collector`（`deploy/docker/go.Dockerfile`，`CMD_PATH=services/rum-collector/cmd/rum-collector`），自动纳入 Trivy 扫描、Syft SBOM 与 cosign 签名；staging/prod overlay 也同步覆盖这 4 个镜像的不可变 tag。

> 这 3 个 Dockerfile 位于 @infra 作用域，基础镜像 `postgres:18-alpine` / `caddy:2-alpine` 的 digest pin 待 @infra 补齐（参考：`postgres:18-alpine@sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5`、`caddy:2-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0`）。`verify-pins.sh` 当前按任务口径校验 `deploy/docker/*.Dockerfile`，后续可将 glob 扩展到全仓库 Dockerfile。

## 5. 本地自检清单

```bash
bash -n scripts/security/verify-pins.sh scripts/security/scan.sh scripts/security/sbom.sh
bash scripts/security/verify-pins.sh
python3 -c 'import yaml,glob; [yaml.safe_load(open(f)) for f in glob.glob(".github/workflows/*.yml")+glob.glob(".gitee/workflows/*.yml")]'
# Dockerfile 语法/构建图检查（需要 Docker + 网络拉取基础镜像；biz 需先 mvn package 生成 JAR）
docker buildx build --check -f deploy/docker/ai.Dockerfile .
docker buildx build --check -f deploy/docker/go.Dockerfile --build-arg CMD_PATH=services/hq-gateway/cmd/hq-gateway .
docker buildx build --check -f deploy/docker/web.Dockerfile .
```

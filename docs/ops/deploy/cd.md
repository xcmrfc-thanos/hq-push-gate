# CI/CD 与多环境发布（GitHub Actions）

本文档说明 `.github/workflows/` 的职责分工、所需凭据/权限、发布门禁与发布/回滚流程。运维执行见 [release-rollback.md](../runbooks/release-rollback.md)。

## 1. 流水线清单

| 工作流 | 文件 | 触发 | 职责 |
|---|---|---|---|
| CI | `.github/workflows/ci.yml` | push `master` / Pull Request | `go`（gofmt / `go mod tidy` / vet / race test）、`java`（先构建安装 `services/rule-core`，再测试 `biz-service` 与 `flink`）、`python`（pip-audit / pytest / ruff）、`web`（npm ci / check / typecheck / test / build）、`proto`（buf lint）、`migrations-and-version`（迁移与链接/门禁脚本校验）、`manifests`（K8s 加固检查与 kustomize 渲染）、`security`（漏洞审计）、`supply-chain`（基础镜像 digest 校验 + Trivy 扫描 + CycloneDX SBOM） |
| Release | `.github/workflows/release.yml` | Tag `v<major>.<minor>.<patch>*` / 手动 `workflow_dispatch` | `verify-release` 校验 `VERSION`/Tag/`CHANGELOG`/迁移/基础镜像 digest → `build-images` 构建并推送 **14 个不可变镜像**到 GHCR → Trivy 镜像扫描 / CycloneDX SBOM / cosign 签名与 attestation → `create-release` 创建 GitHub Release |

`workflow_dispatch` 提供布尔输入 `push_images`（默认 `false`）：为 `false` 时仅执行校验与全量镜像构建验证，不登录 GHCR、不推送镜像、不执行签名步骤，也不创建 Release。

## 2. 所需 Secret 与权限

当前工作流不需要在仓库配置自定义 Secret：

| 项目 | 来源/配置 | 说明 |
|---|---|---|
| `GITHUB_TOKEN` | Actions 自动注入（`secrets.GITHUB_TOKEN`） | `release.yml` 的 `build-images` 作业用于登录 GHCR 并推送镜像 |
| `packages: write` | workflow `permissions` | `build-images` 推送 GHCR 所需 |
| `id-token: write` | workflow `permissions` | cosign keyless（GitHub OIDC）签名所需，无需私钥 Secret |
| `contents: write` | workflow `permissions` | `create-release` 创建 GitHub Release 所需 |

`ci.yml` 仅声明 `contents: read`；`release.yml` 顶层同样为 `contents: read`，仅在需要的作业内提权。仓库不保存集群 kubeconfig、registry 密码或生产审批令牌。

## 3. 门禁与生产发布边界

1. **`release.yml` 只负责校验、镜像构建/推送、供应链扫描/签名与 GitHub Release，不连接 Kubernetes 集群，也不执行 staging/prod 部署。**
2. Tag 触发时 `verify-release` 强校验：`verify_migrations.py`、`apply.sh`/`backup.sh` 语法、`verify-pins.sh`，以及 Tag 必须等于 `v$(cat VERSION)`。
3. 集群发布由具备权限的人员按 [release-rollback.md](../runbooks/release-rollback.md) 手动执行：先 `staging` 渲染/apply 并完成冒烟（登录 → AI 选股 → 策略雷达试跑 → Hook Test Ping → WS 订阅），确认后再执行 `prod`。
4. 生产 `app-secrets` / `reconcile-secrets` 由集群侧 External Secrets 或发布前受控步骤注入；流水线与文档均不保存、不打印 Secret 明文。
5. `deploy/k8s/30-jobs/` 通过 `configMapGenerator` 注入共享库 `scripts-lib`（`scripts/_lib/*.py`）与日频任务脚本（含 `sync-announcements` 与 `compute-daily-scores`）；`backup.sh`/`restore.sh` 已直接内置于 `db-backup` 镜像。
6. 在线服务资源基线：`ai-query` 配置 HPA（`2..8` 副本，内存上限 `512Mi`）；`biz-service` 配置 `-XX:MaxRAMPercentage=65.0` 与内存上限 `1536Mi`。

## 4. Runner 与环境要求

- CI 与 Release 均运行在 GitHub Hosted `ubuntu-latest` Runner（作业超时 5–25 分钟）。
- 运行时版本：Go `1.27`（以 `go.mod` 为准）、JDK `21`（temurin，`rule-core` / `biz-service` / `flink`）、Python `3.13`、Node `24`。
- `services/biz-service` 与 `services/flink` 构建前须先安装共享模块 `services/rule-core`（`mvn -q -DskipTests install`）。
- 供应链工具：Trivy、Syft（CycloneDX）、cosign（keyless OIDC）；本地复现见 [supply-chain.md](../security/supply-chain.md)。

## 5. 发布步骤（v1.0.0）

1. 确认根 [VERSION](../../../VERSION) 为 `1.0.0` 且 [CHANGELOG.md](../../../CHANGELOG.md) 包含对应 `## [1.0.0]` 段落，提交后打 Tag：`git tag -a v1.0.0 -m "release v1.0.0" && git push origin v1.0.0`（或先 `workflow_dispatch` 且 `push_images=false` 预演）。
2. `verify-release` 输出 `version` 与不可变 `release_tag`（`v<semver>-<short-sha>`）。
3. `build-images` 矩阵构建 **14 个镜像**：
   - 10 个核心业务与计算镜像：`hq-gateway`、`quote-push`、`notify`、`ws-gateway`、`ingest-worker`、`outbox-publisher`、`ai-query`、`web`、`biz-service`、`flink-jobs`
   - 4 个平台与运维镜像：`rum-collector`、`db-backup`、`db-migrate`、`status-page`
   其中 `biz-service` 与 `flink-jobs` 在打包前先执行 Java `21` `mvn -DskipTests package`（依赖 `services/rule-core`）。
4. Tag 触发或 `push_images=true` 时推送 `ghcr.io/<owner>/<image>:v<semver>-<short-sha>` 与 `v<semver>`（owner 自动小写，禁用 `latest`）。
5. 推送后逐镜像执行 Trivy 扫描（`CRITICAL` 阻断）、Syft CycloneDX SBOM 上传与 cosign 签名/attestation。
6. Tag 触发时 `create-release` 从 `CHANGELOG.md` 提取对应版本段落创建 GitHub Release。
7. 集群发布按 [release-rollback.md](../runbooks/release-rollback.md) 手动执行 `staging` → 冒烟 → `prod`。

## 6. 本地预检

```bash
# 校验工作流 YAML 与脚本语法
python3 -c 'import yaml,glob; [yaml.safe_load(open(f)) for f in glob.glob(".github/workflows/*.yml")]'
bash -n scripts/security/scan.sh scripts/security/sbom.sh scripts/security/verify-pins.sh

# 校验迁移、基础镜像 digest 与文档链接
python3 scripts/migrate/verify_migrations.py
bash scripts/security/verify-pins.sh
python3 scripts/docs/check-links.py

# 校验 kustomize 渲染（含 configMapGenerator 的目录需 --load-restrictor=LoadRestrictionsNone）
kubectl kustomize deploy/k8s/00-platform >/dev/null
kubectl kustomize deploy/k8s/10-config >/dev/null
kubectl kustomize deploy/k8s/20-workloads >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/30-jobs >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/40-stateful >/dev/null
kubectl kustomize deploy/k8s/40-obs-local >/dev/null
kubectl kustomize deploy/k8s/50-edge >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/staging >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/prod >/dev/null
kubectl kustomize deploy/k8s/chaos >/dev/null
```

## 7. 依赖更新自动化

`.github/dependabot.yml` 定期扫描仓库依赖更新：`gomod`（`/`）、`maven`（`/services/rule-core`、`/services/biz-service`、`/services/flink`）、`pip`（`/services/ai-query`）、`npm`（`/web`）、`docker`（`/deploy/docker` 等 Dockerfile 目录）、`github-actions`（`/`）。

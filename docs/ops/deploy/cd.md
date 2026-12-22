# CI/CD 与多环境发布（GitHub Actions）

本文档说明 `.github/workflows/` 的职责分工、所需凭据/权限、发布门禁与发布/回滚流程。目标口径见 `docs/plans/archive/13-生产就绪清单.md` P0-6 与 `deploy/k8s/RUNBOOK-发布与回滚.md`。

## 1. 流水线清单

| 工作流 | 文件 | 触发 | 职责 |
|---|---|---|---|
| CI | `.github/workflows/ci.yml` | push `master` / Pull Request | `go`（gofmt / `go mod tidy` / vet / race test）、`java`（biz-service 与 flink 测试）、`python`（pip-audit / pytest）、`web`（npm ci / check / typecheck / test / build）、`proto`（buf lint）、`migrations-and-version`（迁移静态校验与脚本语法）、`manifests`（K8s 加固检查与 kustomize 渲染）、`security`（govulncheck / npm audit / pip-audit / osv-scanner）、`supply-chain`（基础镜像 digest 校验 + Trivy 仓库扫描 + CycloneDX SBOM） |
| Release | `.github/workflows/release.yml` | Tag `v<major>.<minor>.<patch>*` / 手动 `workflow_dispatch` | `verify-release` 校验 VERSION/Tag/迁移/基础镜像 digest → `build-images` 构建并推送 13 个镜像到 GHCR → Trivy 镜像扫描 / CycloneDX SBOM / cosign 签名与 attestation → `create-release` 创建 GitHub Release |

`workflow_dispatch` 提供布尔输入 `push_images`（默认 `false`）：为 `false` 时仅执行校验与全量镜像构建验证，不登录 GHCR、不推送镜像、不执行扫描/签名步骤，也不创建 Release。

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
3. `ci.yml` 在 push `master` 与所有 PR 上运行；PR 连续提交会取消旧 run，`master` 不取消，确保主干每次合入完整验收。`security` 与 `supply-chain` 中的依赖审计和 digest pin 为阻断门禁，Trivy 扫描当前为非阻断（`continue-on-error: true`、`exit-code: "0"`），基线清零后按 `docs/ops/security/supply-chain.md` 收紧。
4. 集群发布由具备权限的人员按 `deploy/k8s/RUNBOOK-发布与回滚.md` 手动执行：先 `staging` 渲染/apply 并按 RUNBOOK 第 3 节完成冒烟（登录 → AI 选股 → 策略雷达试跑 → Hook Test Ping → WS 订阅），确认后再执行 `prod`。生产操作权限由集群侧 kubeconfig/审批流程控制，不在 GitHub workflow 内。
5. 生产 `app-secrets` / `reconcile-secrets` 由集群侧 External Secrets 或发布前受控步骤注入；流水线与文档均不保存、不打印 Secret 明文。

## 4. Runner 与环境要求

- CI 与 Release 均运行在 GitHub Hosted `ubuntu-latest` Runner，按作业超时上限执行（5–25 分钟）。
- 语言版本由 workflow 显式安装：Go 使用 `go.mod`（当前 1.27）、JDK 21（temurin，biz-service 与 flink）、Python 3.13、Node 24；`proto` 使用 `bufbuild/buf-setup-action@v1`；`manifests` 使用 `azure/setup-kubectl@v4`（kubectl v1.33.9）。
- 供应链工具由固定版本 Action 安装，无需 Runner 预装：`aquasecurity/trivy-action@0.28.0`、`anchore/sbom-action@v0.17.9`（Syft）、`sigstore/cosign-installer@v3.8.1`。
- 本地复现 `scripts/security/scan.sh` / `sbom.sh` 时，脚本要求本机具备 Trivy v0.58.1 / Syft v1.18.1（缺失时给出固定版本安装提示并退出码 127）。

## 5. 发布步骤（与 RUNBOOK 对齐）

1. 更新根 `VERSION` 与 `CHANGELOG.md`，提交后打 Tag：`git tag -a v0.2.0 -m "release v0.2.0" && git push origin v0.2.0`（也可先 `workflow_dispatch` 且 `push_images=false` 预演）。
2. `verify-release` 执行：`python3 scripts/migrate/verify_migrations.py`、`bash -n scripts/migrate/apply.sh scripts/backup/backup.sh`、`bash scripts/security/verify-pins.sh`，并校验 `Tag == v$(cat VERSION)`；输出 `version` 与不可变 `release_tag`（`v<semver>-<short-sha>`）。
3. `build-images` 矩阵构建 13 个镜像（9 个业务服务：`hq-gateway`、`quote-push`、`notify`、`ws-gateway`、`ingest-worker`、`outbox-publisher`、`ai-query`、`web`、`biz-service`；3 个 infra 工具镜像：`db-backup`、`db-migrate`、`status-page`；以及 `rum-collector`），`biz-service` 先以 Java 21 执行 `mvn -DskipTests package`。
4. Tag 触发或 `push_images=true` 时：以 `GITHUB_TOKEN` 登录 GHCR，推送 `ghcr.io/<owner>/<image>:v<semver>-<short-sha>` 与 `ghcr.io/<owner>/<image>:v<semver>`（不使用 `latest`），并按镜像名隔离 GHA 构建缓存。
5. 推送后逐镜像执行 Trivy 扫描（`HIGH,CRITICAL`、`ignore-unfixed`、非阻断）、`anchore/sbom-action` 生成 CycloneDX SBOM 并上传 artifact（`sbom-<image>.cdx.json`，缺失即失败）、`cosign sign --yes <image>@<digest>` 与 `cosign attest --yes --type cyclonedx`（keyless OIDC）。
6. Tag 触发时 `create-release` 从 `CHANGELOG.md` 提取对应版本段落（匹配不到时回退为 `Release v<ver>`），追加不可变镜像 Tag 说明，通过 `softprops/action-gh-release@v2` 创建 GitHub Release。
7. 集群发布：按 `deploy/k8s/RUNBOOK-发布与回滚.md` 手动执行 staging → 冒烟 → prod；数据库迁移遵循「先扩后缩」与备份前置要求，迁移 Job 见 `docs/ops/deploy/migrations.md`。
8. 回滚：使用 RUNBOOK 的 `kubectl rollout undo` / Flink Savepoint 流程；镜像 tag 不可变，回滚即切回上一 release tag。

## 6. 本地预检

```bash
# 校验工作流 YAML 与供应链脚本语法
python3 -c 'import yaml,glob; [yaml.safe_load(open(f)) for f in glob.glob(".github/workflows/*.yml")]'
bash -n scripts/security/scan.sh scripts/security/sbom.sh scripts/security/verify-pins.sh

# 校验迁移脚本与基础镜像 digest pin
python3 scripts/migrate/verify_migrations.py
bash scripts/security/verify-pins.sh

# 校验 overlay 渲染（需要 kubectl/kustomize；30-jobs 需 --load-restrictor 由根目录构建）
kubectl kustomize deploy/k8s/00-platform >/dev/null
kubectl kustomize deploy/k8s/10-config >/dev/null
kubectl kustomize deploy/k8s/20-workloads >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/30-jobs >/dev/null
kubectl kustomize deploy/k8s/overlays/dev-desktop >/dev/null
# staging/prod 含 30-jobs 的 configMapGenerator（../../../scripts 相对 deploy/k8s/overlays/{env} 解析到仓库根 scripts），需关闭 load restrictor
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/staging >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/prod >/dev/null
kubectl kustomize deploy/k8s/chaos >/dev/null
```

## 7. CI 与 Release 一致性说明

- 门禁命令共用同一份仓库脚本：`scripts/security/verify-pins.sh` 同时在 `ci.yml` 的 `supply-chain` 与 `release.yml` 的 `verify-release` 中执行；`scripts/migrate/verify_migrations.py` 同时在 `ci.yml` 的 `migrations-and-version` 与 `release.yml` 的 `verify-release` 中执行。
- 工具版本在 CI 与 Release 保持一致：Go 以 `go.mod` 为准、JDK 21、Python 3.13、Node 24；依赖审计使用固定版本 `govulncheck@v1.10.0`、`osv-scanner@v2.7.1`、`pip-audit`、`npm audit`。
- 供应链扫描/签名在 `ci.yml` 覆盖仓库文件系统与仓库 SBOM，在 `release.yml` 覆盖每个发布镜像的 Trivy 扫描、CycloneDX SBOM 与 cosign 签名/attestation；工具缺失时 Action 或脚本显式失败/告警，不会静默跳过。
- `.github/dependabot.yml` 按周为 7 个生态目录提交依赖更新 PR：`gomod`（`/`）、`maven`（`/services/biz-service`、`/services/flink`）、`pip`（`/services/ai-query`）、`npm`（`/web`）、`docker`（`/deploy/docker`）、`github-actions`（`/`）。

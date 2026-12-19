# CI/CD 与多环境发布（Gitee Go / GitHub Actions）

本文档说明 `.gitee/workflows/` 与 `.github/workflows/` 的职责分工、所需 Secrets、人工审批门禁与发布/回滚流程。目标口径见 `docs/13` P0-6 与 `deploy/k8s/RUNBOOK-发布与回滚.md`。

## 1. 流水线清单

| 平台 | 文件 | 触发 | 职责 |
|---|---|---|---|
| GitHub | `.github/workflows/ci.yml` | push `master` / PR | Go / Java / Python / Web / buf 契约 / 迁移校验 / 依赖与供应链扫描 |
| GitHub | `.github/workflows/release.yml` | Tag `v*` / 手动 | 校验 VERSION/Tag/CHANGELOG → 构建 13 镜像并推送 GHCR → Trivy 扫描 / CycloneDX SBOM / cosign 签名 → GitHub Release |
| Gitee Go | `.gitee/workflows/ci.yml` | push `master` / PR | 与 GitHub CI 同口径的 Go / Java / Python / Web / 契约 / 迁移门禁 |
| Gitee Go | `.gitee/workflows/cd.yml` | Tag `v*` | 校验发布元数据 → 构建/扫描/SBOM/签名 13 镜像 → `staging` overlay 发布 → 人工审批后 `prod` overlay 发布 |

> Gitee Go 经典版默认从仓库根 `.workflow/` 读取流水线；本仓库按 CI 作用域将源文件放在 `.gitee/workflows/`。接入 Gitee Go 时在控制台导入对应 YAML，或在部署分支执行 `mkdir -p .workflow && cp .gitee/workflows/*.yml .workflow/` 后启用。

## 2. Gitee CD 所需 Secrets（占位符，不入库）

在 Gitee 仓库「管理 → 流水线 → 环境变量/密钥」中配置以下 Secret（名称与 `.gitee/workflows/cd.yml` 中 `${{ secrets.XXX }}` 一致）：

| Secret | 必填 | 说明 |
|---|---|---|
| `REGISTRY_HOST` | 是 | 镜像仓库地址（如 `registry.gitee.com/<org>` 或自建 Harbor 域名） |
| `REGISTRY_USERNAME` | 是 | 镜像仓库推送账号 |
| `REGISTRY_PASSWORD` | 是 | 镜像仓库推送令牌/密码 |
| `KUBECONFIG_STAGING` | 是 | staging 集群 kubeconfig 完整内容（建议使用最小权限 ServiceAccount） |
| `KUBECONFIG_PROD` | 是 | prod 集群 kubeconfig 完整内容（仅生产审批后使用） |
| `PROD_DEPLOY_APPROVAL` | 是 | 生产发布审批令牌；必须等于 `approved`，否则 `deploy-prod` 阶段失败关闭 |
| `COSIGN_PRIVATE_KEY` / `COSIGN_PASSWORD` | 建议 | 如需密钥式签名；keyless 签名需 Runner 配置 OIDC（`id-token`） |
| `TRIVY_*` / `SYFT_*` | 否 | 仅当使用私有漏洞库/离线数据库时需要 |

GitHub 侧使用内置 `GITHUB_TOKEN` 推送 GHCR 与创建 Release；cosign keyless 使用 GitHub OIDC（workflow 已声明 `id-token: write`），无需额外 Secret。若需密钥式签名，可在仓库 Secrets 配置 `COSIGN_PRIVATE_KEY` 与 `COSIGN_PASSWORD`。

## 3. 人工审批与生产门禁

1. Gitee Go 中为 `cd` 流水线开启**生产环境人工审批**（或仅允许受保护 Tag 触发）。
2. 审批通过后由审批人/环境变量将 `PROD_DEPLOY_APPROVAL` 置为 `approved`；未审批时 `deploy-prod` 阶段在第一条命令即失败，不会渲染或 apply prod overlay。
3. 生产发布前必须完成 `deploy-staging` 及 RUNBOOK 第 3 节预发冒烟（登录 → AI 选股 → 策略雷达试跑 → Hook Test Ping → WS 订阅）。
4. 生产 `app-secrets` / `reconcile-secrets` 由集群侧 External Secrets 或发布前受控步骤注入；流水线不创建、不打印 Secret 明文。

## 4. Runner 工具要求

`deploy` / `build-images` 阶段在受控 Runner 上执行，需预装：

- `docker`（含 buildx 可选）与可访问镜像仓库的网络；
- `mvn` + JDK 21（biz-service 打包）、`go` 1.27（如 Runner 复用 Go 缓存）；
- `kustomize`（v5.x，`kustomize edit set image` / `kustomize build`）与 `kubectl`（v1.30+）；
- `trivy`、`syft`、`cosign`（版本与 `scripts/security/scan.sh` / `sbom.sh` 一致；缺失时脚本给出明确安装提示）；
- `python3`、`bash`、`git`。

GitHub Hosted Runner 无需预装 trivy/syft/cosign：release workflow 通过固定版本 Action 安装（`aquasecurity/trivy-action`、`anchore/sbom-action`、`sigstore/cosign-installer`）。

## 5. 发布步骤（与 RUNBOOK 对齐）

1. 更新 `VERSION` 与 `CHANGELOG.md`，提交后打 Tag：`git tag -a v0.2.0 -m "release v0.2.0" && git push origin v0.2.0`。
2. 流水线校验 `Tag == v$(cat VERSION)`、CHANGELOG 版本段、迁移脚本与 Dockerfile digest pin。
3. 构建 13 个镜像（9 个业务服务 + `db-backup` / `db-migrate` / `status-page` 3 个 infra 工具镜像 + `rum-collector`），统一使用不可变 tag `v<semver>-<short-sha>`（同时推送 `v<semver>` 便于人工检索，但不使用 `latest`）。
4. 对每个镜像执行 Trivy 扫描、生成 CycloneDX SBOM、使用 cosign 对镜像 digest 签名。
5. staging 发布：流水线把 `deploy` 与 `scripts` 按原目录层级复制到临时目录（30-jobs configMapGenerator 依赖 `../../../scripts/*`），在 `overlays/staging` 执行 `kustomize edit set image ...:<release-tag>` 后 `kustomize build --load-restrictor LoadRestrictionsNone | kubectl apply -f -`，并等待各 Deployment `rollout status`。
6. prod 发布：人工审批后同样以 `overlays/prod` 渲染并 apply；数据库迁移遵循 RUNBOOK「先扩后缩」与备份前置要求。
7. 回滚：使用 `deploy/k8s/RUNBOOK-发布与回滚.md` 的 `kubectl rollout undo` / Flink Savepoint 流程；镜像 tag 不可变，回滚即切回上一 release tag。

## 6. 本地预检

```bash
# 校验工作流 YAML 与脚本语法
python3 -c 'import yaml,glob; [yaml.safe_load(open(f)) for f in glob.glob(".github/workflows/*.yml")+glob.glob(".gitee/workflows/*.yml")]'
bash -n scripts/security/scan.sh scripts/security/sbom.sh scripts/security/verify-pins.sh

# 校验 overlay 渲染（需要 kubectl/kustomize；30-jobs 需 --load-restrictor 由根目录构建）
kubectl kustomize deploy/k8s/00-platform >/dev/null
kubectl kustomize deploy/k8s/20-workloads >/dev/null
kubectl kustomize deploy/k8s/overlays/dev-desktop >/dev/null
# staging/prod 含 30-jobs 的 configMapGenerator（../../../scripts 相对 deploy/k8s/overlays/{env} 解析到仓库根 scripts），需关闭 load restrictor
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/staging >/dev/null
kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/prod >/dev/null
```

## 7. 与 GitHub 行为一致性说明

- CI 门禁命令与工具版本（Go 1.27 / JDK 21 / Python 3.12 / Node 24 / govulncheck v1.10.0 / osv-scanner v2.7.1 / buf v1.47.2）在两端保持一致；
- GitHub `release.yml` 与 Gitee `cd.yml` 使用相同的不可变 tag 规则与相同的 13 个镜像矩阵；
- 供应链扫描/签名在两端均接入，工具缺失时脚本 fail-safe 退出并提示，不会静默跳过（Gitee CD 中 cosign 缺失会显式 WARN 并需在 Runner 补齐，生产环境建议改为阻断）。

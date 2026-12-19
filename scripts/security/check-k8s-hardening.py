#!/usr/bin/env python3
"""K8s 工作负载加固与成本标签静态检查（CI/本地，无集群依赖）。

检查项：
1. deploy/k8s/20-workloads/*.yaml 中所有 Deployment/CronJob：
   - 一致标签：app / app.kubernetes.io/name / app.kubernetes.io/part-of / app.kubernetes.io/managed-by / team；
   - Pod securityContext：runAsNonRoot=true、runAsUser/runAsGroup 非 0、seccompProfile=RuntimeDefault；
   - 容器 securityContext：allowPrivilegeEscalation=false、readOnlyRootFilesystem=true、capabilities.drop 含 ALL；
   - 容器 resources.requests/limits 同时声明 cpu 与 memory；
   - Deployment 具备 revisionHistoryLimit / progressDeadlineSeconds（回滚友好）。
2. deploy/k8s/00-platform/：Namespace 具备 team / app.kubernetes.io/part-of 标签；
   业务命名空间具备 ResourceQuota（requests/limits cpu+memory）与 LimitRange。
3. deploy/k8s/overlays/{dev-desktop,staging,prod}/kustomization.yaml：
   labels/commonLabels 包含 environment 与 team 成本标签。
"""
from __future__ import annotations

import pathlib
import sys

import yaml

ROOT = pathlib.Path(__file__).resolve().parents[2]
WORKLOAD_DIR = ROOT / "deploy/k8s/20-workloads"
PLATFORM_DIR = ROOT / "deploy/k8s/00-platform"
OVERLAY_DIR = ROOT / "deploy/k8s/overlays"

REQUIRED_WORKLOAD_LABELS = [
    "app",
    "app.kubernetes.io/name",
    "app.kubernetes.io/part-of",
    "app.kubernetes.io/managed-by",
    "team",
]
APP_NAMESPACES = {"ns-realtime", "ns-push", "ns-query", "ns-ai", "ns-offline", "ns-web"}

errors: list[str] = []


def load_docs(path: pathlib.Path) -> list[dict]:
    with path.open(encoding="utf-8") as fh:
        return [d for d in yaml.safe_load_all(fh) if isinstance(d, dict)]


def err(msg: str) -> None:
    errors.append(msg)


def check_pod_spec(where: str, pod: dict, labels_ctx: dict, is_deployment: bool) -> None:
    for key in REQUIRED_WORKLOAD_LABELS:
        if not labels_ctx.get(key):
            err(f"{where}: 缺少标签 {key}")

    sc = pod.get("securityContext") or {}
    if sc.get("runAsNonRoot") is not True:
        err(f"{where}: pod securityContext.runAsNonRoot 必须为 true")
    for key in ("runAsUser", "runAsGroup"):
        val = sc.get(key)
        if not isinstance(val, int) or val <= 0:
            err(f"{where}: pod securityContext.{key} 必须为非 0 整数（当前 {val!r}）")
    if (sc.get("seccompProfile") or {}).get("type") != "RuntimeDefault":
        err(f"{where}: pod securityContext.seccompProfile.type 必须为 RuntimeDefault")

    containers = pod.get("containers") or []
    if not containers:
        err(f"{where}: 未声明 containers")
    for c in containers:
        cname = c.get("name", "<unnamed>")
        cwhere = f"{where} container[{cname}]"
        if not c.get("image"):
            err(f"{cwhere}: 缺少 image")
        if c.get("imagePullPolicy") not in ("IfNotPresent", "Always"):
            err(f"{cwhere}: imagePullPolicy 建议显式声明 IfNotPresent/Always")
        csc = c.get("securityContext") or {}
        if csc.get("allowPrivilegeEscalation") is not False:
            err(f"{cwhere}: securityContext.allowPrivilegeEscalation 必须为 false")
        if csc.get("readOnlyRootFilesystem") is not True:
            err(f"{cwhere}: securityContext.readOnlyRootFilesystem 必须为 true")
        drops = ((csc.get("capabilities") or {}).get("drop")) or []
        if "ALL" not in [str(x).upper() for x in drops]:
            err(f"{cwhere}: securityContext.capabilities.drop 必须包含 ALL")
        res = c.get("resources") or {}
        for section in ("requests", "limits"):
            for rkey in ("cpu", "memory"):
                if not (res.get(section) or {}).get(rkey):
                    err(f"{cwhere}: resources.{section}.{rkey} 缺失")


def check_workloads() -> None:
    files = sorted(WORKLOAD_DIR.glob("*.yaml"))
    if not files:
        err("deploy/k8s/20-workloads 下没有 YAML")
        return
    for path in files:
        for doc in load_docs(path):
            kind = doc.get("kind")
            if kind not in ("Deployment", "CronJob"):
                continue
            name = (doc.get("metadata") or {}).get("name", "<unnamed>")
            where = f"{path.relative_to(ROOT)} {kind}/{name}"
            meta_labels = (doc.get("metadata") or {}).get("labels") or {}
            if kind == "Deployment":
                spec = doc.get("spec") or {}
                tmpl = (spec.get("template") or {})
                pod = tmpl.get("spec") or {}
                tmpl_labels = (tmpl.get("metadata") or {}).get("labels") or {}
                if not isinstance(spec.get("revisionHistoryLimit"), int) or spec.get("revisionHistoryLimit", 0) < 1:
                    err(f"{where}: 缺少 revisionHistoryLimit（回滚友好）")
                if not isinstance(spec.get("progressDeadlineSeconds"), int) or spec.get("progressDeadlineSeconds", 0) <= 0:
                    err(f"{where}: 缺少 progressDeadlineSeconds（回滚友好）")
                # 元数据与 Pod 模板标签合并校验（overlay 会追加 environment 等）
                merged = {**meta_labels, **tmpl_labels}
                check_pod_spec(where, pod, merged, is_deployment=True)
            else:
                job_spec = ((doc.get("spec") or {}).get("jobTemplate") or {}).get("spec") or {}
                tmpl = job_spec.get("template") or {}
                pod = tmpl.get("spec") or {}
                tmpl_labels = (tmpl.get("metadata") or {}).get("labels") or {}
                merged = {**meta_labels, **tmpl_labels}
                check_pod_spec(where, pod, merged, is_deployment=False)


def check_rum_collector() -> None:
    """obs 的 rum-collector（40-stateful）在存在时校验其 securityContext 与资源声明。"""
    path = ROOT / "deploy/k8s/40-stateful/observability-rum-collector.yaml"
    if not path.is_file():
        return
    for doc in load_docs(path):
        if doc.get("kind") != "Deployment" or (doc.get("metadata") or {}).get("name") != "rum-collector":
            continue
        pod = ((doc.get("spec") or {}).get("template") or {}).get("spec") or {}
        pod_sc = pod.get("securityContext") or {}
        containers = pod.get("containers") or []
        if not containers:
            err(f"{path.relative_to(ROOT)}: rum-collector 未声明 containers")
            continue
        c = containers[0]
        csc = c.get("securityContext") or {}
        sc = {**pod_sc, **csc}
        if sc.get("runAsNonRoot") is not True:
            err(f"{path.relative_to(ROOT)}: rum-collector 缺少 runAsNonRoot: true")
        if sc.get("allowPrivilegeEscalation") is not False:
            err(f"{path.relative_to(ROOT)}: rum-collector 缺少 allowPrivilegeEscalation: false")
        if sc.get("readOnlyRootFilesystem") is not True:
            err(f"{path.relative_to(ROOT)}: rum-collector 缺少 readOnlyRootFilesystem: true")
        res = c.get("resources") or {}
        for section in ("requests", "limits"):
            for rkey in ("cpu", "memory"):
                if not (res.get(section) or {}).get(rkey):
                    err(f"{path.relative_to(ROOT)}: rum-collector resources.{section}.{rkey} 缺失")


def check_platform() -> None:
    ns_labels: dict[str, dict] = {}
    quotas: set[str] = set()
    limitranges: set[str] = set()

    for path in sorted(PLATFORM_DIR.glob("*.yaml")):
        for doc in load_docs(path):
            kind = doc.get("kind")
            meta = doc.get("metadata") or {}
            ns = meta.get("namespace")
            name = meta.get("name")
            if kind == "Namespace":
                ns_labels[name] = meta.get("labels") or {}
            elif kind == "ResourceQuota":
                quotas.add(ns)
                hard = (doc.get("spec") or {}).get("hard") or {}
                for k in ("requests.cpu", "requests.memory", "limits.cpu", "limits.memory"):
                    if k not in hard:
                        err(f"{path.relative_to(ROOT)} ResourceQuota/{name} ({ns}): 缺少 hard.{k}")
            elif kind == "LimitRange":
                limitranges.add(ns)
                limits = (doc.get("spec") or {}).get("limits") or []
                if not limits:
                    err(f"{path.relative_to(ROOT)} LimitRange/{name} ({ns}): limits 为空")

    for ns in sorted(APP_NAMESPACES | {"ns-infra"}):
        if ns not in ns_labels:
            err(f"00-platform: 缺少 Namespace/{ns}")
            continue
        labels = ns_labels[ns]
        for key in ("team", "app.kubernetes.io/part-of"):
            if not labels.get(key):
                err(f"Namespace/{ns}: 缺少标签 {key}")
    for ns in sorted(APP_NAMESPACES):
        if ns not in quotas:
            err(f"Namespace/{ns}: 缺少 ResourceQuota")
        if ns not in limitranges:
            err(f"Namespace/{ns}: 缺少 LimitRange")


BASE_IMAGES = (
    "hq-gateway",
    "quote-push",
    "notify",
    "ws-gateway",
    "ingest-worker",
    "outbox-publisher",
    "biz-service",
    "ai-query",
    "web",
)
# staging/prod 额外包含 infra 的 30-jobs/50-edge 工具镜像（backup/migrate/status-page）
TOOL_IMAGES = ("db-backup", "db-migrate", "status-page")
RUM_IMAGES = ("rum-collector",)


def check_overlays() -> None:
    for env in ("dev-desktop", "staging", "prod"):
        path = OVERLAY_DIR / env / "kustomization.yaml"
        if not path.is_file():
            err(f"缺少 overlay: {path.relative_to(ROOT)}")
            continue
        k = yaml.safe_load(path.read_text(encoding="utf-8")) or {}
        pairs: list[dict] = []
        if isinstance(k.get("commonLabels"), dict):
            pairs.append(k["commonLabels"])
        for item in k.get("labels") or []:
            if isinstance(item, dict) and isinstance(item.get("pairs"), dict):
                pairs.append(item["pairs"])
        merged: dict = {}
        for p in pairs:
            merged.update(p)
        for key in ("environment", "team"):
            if not merged.get(key):
                err(f"{path.relative_to(ROOT)}: 缺少成本标签 {key}（labels/commonLabels）")

        # 镜像覆盖：9 个服务都必须被 overlay 改写（name 必须与 base 的 ghcr.io/hqpush/<svc> 一致，
        # 否则 web 等镜像不会被 kustomize 替换）；staging/prod 禁止 latest 类可变 tag。
        images = {}
        for item in k.get("images") or []:
            if isinstance(item, dict) and item.get("name"):
                images[item["name"]] = item
        expected_images = BASE_IMAGES + ((TOOL_IMAGES + RUM_IMAGES) if env in ("staging", "prod") else ())
        for svc in expected_images:
            ref = f"ghcr.io/hqpush/{svc}"
            item = images.get(ref)
            if item is None:
                err(f"{path.relative_to(ROOT)}: images 缺少 {ref}（必须与 base 镜像名一致）")
                continue
            tag = str(item.get("newTag") or "")
            if not tag:
                err(f"{path.relative_to(ROOT)}: {ref} 缺少 newTag")
            if tag == "latest" or tag.endswith("-latest"):
                err(f"{path.relative_to(ROOT)}: {ref} 使用了可变 tag {tag!r}（staging/prod 必须用不可变 release tag）")

        resources = set(k.get("resources") or [])
        for required in ("../../00-platform", "../../20-workloads"):
            if required not in resources:
                err(f"{path.relative_to(ROOT)}: resources 缺少 {required}")
        if env in ("staging", "prod"):
            for required in ("../../30-jobs", "../../50-edge"):
                if required not in resources:
                    err(f"{path.relative_to(ROOT)}: resources 缺少 {required}")
            if not k.get("patches"):
                err(f"{path.relative_to(ROOT)}: 缺少环境配置/副本 patches")
        if env == "prod" and "../../40-stateful" not in resources:
            err(f"{path.relative_to(ROOT)}: resources 缺少 ../../40-stateful")


def main() -> int:
    check_workloads()
    check_rum_collector()
    check_platform()
    check_overlays()
    if errors:
        for e in errors:
            print(f"ERROR: {e}", file=sys.stderr)
        print(f"K8s 加固检查失败：{len(errors)} 项", file=sys.stderr)
        return 1
    print("K8s 加固/成本标签检查通过：20-workloads、00-platform、overlays")
    return 0


if __name__ == "__main__":
    sys.exit(main())

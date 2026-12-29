#!/usr/bin/env python3
"""K8s workload hardening, cost labels, and secretKeyRef static validation (no cluster required).

Checks:
1. deploy/k8s/20-workloads/*.yaml (Deployment/CronJob):
   - Required labels: app / app.kubernetes.io/name / app.kubernetes.io/part-of / app.kubernetes.io/managed-by / team
   - Pod securityContext: runAsNonRoot=true, runAsUser/runAsGroup > 0, seccompProfile=RuntimeDefault
   - Container securityContext: allowPrivilegeEscalation=false, readOnlyRootFilesystem=true, capabilities.drop has ALL
   - Container image, imagePullPolicy (IfNotPresent/Always), resources.requests/limits cpu+memory
   - Deployment revisionHistoryLimit and progressDeadlineSeconds
2. deploy/k8s/30-jobs/*.yaml (Job/CronJob): strict pod/container securityContext, imagePullPolicy, resources
3. deploy/k8s/40-obs-local/*.yaml (Deployment/StatefulSet): pod/container securityContext, resources
4. deploy/k8s/40-stateful/*.yaml (Deployment/DaemonSet/StatefulSet): image + resources for all;
   securityContext checks on rum-collector, alloy, grafana, node-exporter
5. deploy/k8s/50-edge/status-page.yaml (Deployment): pod/container securityContext, resources
6. deploy/k8s/00-platform/: Namespace labels, ResourceQuota, LimitRange
7. deploy/k8s/overlays/{dev-desktop,staging,prod}/kustomization.yaml: labels, immutable image tags, resources
8. Cross-manifest secretKeyRef check across deploy/k8s/**/*.yaml against Secret and ExternalSecret definitions
"""
from __future__ import annotations

import pathlib
import sys
from collections.abc import Iterator
from typing import Any

import yaml

ROOT = pathlib.Path(__file__).resolve().parents[2]
K8S_DIR = ROOT / "deploy/k8s"
WORKLOAD_DIR = K8S_DIR / "20-workloads"
JOBS_DIR = K8S_DIR / "30-jobs"
STATEFUL_DIR = K8S_DIR / "40-stateful"
OBS_LOCAL_DIR = K8S_DIR / "40-obs-local"
STATUS_PAGE_FILE = K8S_DIR / "50-edge/status-page.yaml"
PLATFORM_DIR = K8S_DIR / "00-platform"
OVERLAY_DIR = K8S_DIR / "overlays"

REQUIRED_WORKLOAD_LABELS = [
    "app",
    "app.kubernetes.io/name",
    "app.kubernetes.io/part-of",
    "app.kubernetes.io/managed-by",
    "team",
]
APP_NAMESPACES = {"ns-realtime", "ns-push", "ns-query", "ns-ai", "ns-offline", "ns-web"}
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
TOOL_IMAGES = ("db-backup", "db-migrate", "status-page")
RUM_IMAGES = ("rum-collector",)

errors: list[str] = []


def load_docs(path: pathlib.Path) -> list[dict[str, Any]]:
    with path.open(encoding="utf-8") as fh:
        return [d for d in yaml.safe_load_all(fh) if isinstance(d, dict)]


def err(msg: str) -> None:
    errors.append(msg)


def extract_pod_and_labels(doc: dict[str, Any]) -> tuple[dict[str, Any], dict[str, Any]]:
    meta_labels = (doc.get("metadata") or {}).get("labels") or {}
    spec = doc.get("spec") or {}
    if doc.get("kind") == "CronJob":
        tmpl = ((spec.get("jobTemplate") or {}).get("spec") or {}).get("template") or {}
    else:
        tmpl = spec.get("template") or {}
    tmpl_labels = (tmpl.get("metadata") or {}).get("labels") or {}
    return tmpl.get("spec") or {}, {**meta_labels, **tmpl_labels}


def check_resources(cwhere: str, container: dict[str, Any]) -> None:
    if not container.get("image"):
        err(f"{cwhere}: missing image")
    res = container.get("resources") or {}
    for section in ("requests", "limits"):
        for rkey in ("cpu", "memory"):
            if not (res.get(section) or {}).get(rkey):
                err(f"{cwhere}: resources.{section}.{rkey} missing")


def check_pod_spec(
    where: str,
    pod: dict[str, Any],
    labels_ctx: dict[str, Any],
    *,
    require_labels: bool = True,
    require_run_as_group: bool = True,
    require_pull_policy: bool = True,
    require_readonly_fs: bool = True,
    require_seccomp: bool = True,
) -> None:
    if require_labels:
        for key in REQUIRED_WORKLOAD_LABELS:
            if not labels_ctx.get(key):
                err(f"{where}: missing label {key}")

    sc = pod.get("securityContext") or {}
    if sc.get("runAsNonRoot") is not True:
        err(f"{where}: pod securityContext.runAsNonRoot must be true")
    user_keys = ("runAsUser", "runAsGroup") if require_run_as_group else ("runAsUser",)
    for key in user_keys:
        val = sc.get(key)
        if not isinstance(val, int) or val <= 0:
            err(f"{where}: pod securityContext.{key} must be a positive int (got {val!r})")
    if require_seccomp and (sc.get("seccompProfile") or {}).get("type") != "RuntimeDefault":
        err(f"{where}: pod securityContext.seccompProfile.type must be RuntimeDefault")

    containers = pod.get("containers") or []
    if not containers:
        err(f"{where}: missing containers")
    for c in containers:
        cname = c.get("name", "<unnamed>")
        cwhere = f"{where} container[{cname}]"
        check_resources(cwhere, c)
        if require_pull_policy and c.get("imagePullPolicy") not in ("IfNotPresent", "Always"):
            err(f"{cwhere}: imagePullPolicy should be IfNotPresent or Always")
        csc = c.get("securityContext") or {}
        if csc.get("allowPrivilegeEscalation") is not False:
            err(f"{cwhere}: securityContext.allowPrivilegeEscalation must be false")
        if require_readonly_fs and csc.get("readOnlyRootFilesystem") is not True:
            err(f"{cwhere}: securityContext.readOnlyRootFilesystem must be true")
        drops = ((csc.get("capabilities") or {}).get("drop")) or []
        if "ALL" not in [str(x).upper() for x in drops]:
            err(f"{cwhere}: securityContext.capabilities.drop must include ALL")


def check_workloads() -> None:
    files = sorted(WORKLOAD_DIR.glob("*.yaml"))
    if not files:
        err("deploy/k8s/20-workloads has no YAML files")
        return
    for path in files:
        for doc in load_docs(path):
            kind = doc.get("kind")
            if kind not in ("Deployment", "CronJob"):
                continue
            name = (doc.get("metadata") or {}).get("name", "<unnamed>")
            where = f"{path.relative_to(ROOT)} {kind}/{name}"
            spec = doc.get("spec") or {}
            if kind == "Deployment":
                if not isinstance(spec.get("revisionHistoryLimit"), int) or spec["revisionHistoryLimit"] < 1:
                    err(f"{where}: missing revisionHistoryLimit")
                if not isinstance(spec.get("progressDeadlineSeconds"), int) or spec["progressDeadlineSeconds"] <= 0:
                    err(f"{where}: missing progressDeadlineSeconds")
            pod, merged_labels = extract_pod_and_labels(doc)
            check_pod_spec(where, pod, merged_labels)


def check_jobs() -> None:
    for path in sorted(JOBS_DIR.glob("*.yaml")):
        for doc in load_docs(path):
            kind = doc.get("kind")
            if kind not in ("Job", "CronJob"):
                continue
            name = (doc.get("metadata") or {}).get("name", "<unnamed>")
            where = f"{path.relative_to(ROOT)} {kind}/{name}"
            pod, merged_labels = extract_pod_and_labels(doc)
            check_pod_spec(where, pod, merged_labels, require_labels=False)


def check_obs_local() -> None:
    for path in sorted(OBS_LOCAL_DIR.glob("*.yaml")):
        for doc in load_docs(path):
            kind = doc.get("kind")
            if kind not in ("Deployment", "StatefulSet", "DaemonSet"):
                continue
            name = (doc.get("metadata") or {}).get("name", "<unnamed>")
            where = f"{path.relative_to(ROOT)} {kind}/{name}"
            pod, merged_labels = extract_pod_and_labels(doc)
            check_pod_spec(where, pod, merged_labels, require_labels=False, require_pull_policy=False)


def check_stateful() -> None:
    for path in sorted(STATEFUL_DIR.glob("*.yaml")):
        for doc in load_docs(path):
            kind = doc.get("kind")
            if kind not in ("Deployment", "StatefulSet", "DaemonSet"):
                continue
            name = (doc.get("metadata") or {}).get("name", "<unnamed>")
            where = f"{path.relative_to(ROOT)} {kind}/{name}"
            pod, merged_labels = extract_pod_and_labels(doc)
            if name in ("rum-collector", "alloy"):
                check_pod_spec(
                    where,
                    pod,
                    merged_labels,
                    require_labels=False,
                    require_pull_policy=(name == "rum-collector"),
                )
            elif name == "grafana":
                check_pod_spec(
                    where,
                    pod,
                    merged_labels,
                    require_labels=False,
                    require_pull_policy=False,
                    require_readonly_fs=False,
                )
            elif name == "node-exporter":
                containers = pod.get("containers") or []
                if not containers:
                    err(f"{where}: missing containers")
                for c in containers:
                    cwhere = f"{where} container[{c.get('name', '<unnamed>')}]"
                    check_resources(cwhere, c)
                    csc = c.get("securityContext") or {}
                    if csc.get("runAsNonRoot") is not True:
                        err(f"{cwhere}: securityContext.runAsNonRoot must be true")
                    if csc.get("allowPrivilegeEscalation") is not False:
                        err(f"{cwhere}: securityContext.allowPrivilegeEscalation must be false")
                    if csc.get("readOnlyRootFilesystem") is not True:
                        err(f"{cwhere}: securityContext.readOnlyRootFilesystem must be true")
            else:
                # Minimal exporter sidecars (kafka-exporter, blackbox-exporter): verify image + resources.
                containers = pod.get("containers") or []
                if not containers:
                    err(f"{where}: missing containers")
                for c in containers:
                    check_resources(f"{where} container[{c.get('name', '<unnamed>')}]", c)


def check_status_page() -> None:
    if not STATUS_PAGE_FILE.is_file():
        return
    for doc in load_docs(STATUS_PAGE_FILE):
        if doc.get("kind") != "Deployment":
            continue
        name = (doc.get("metadata") or {}).get("name", "<unnamed>")
        where = f"{STATUS_PAGE_FILE.relative_to(ROOT)} Deployment/{name}"
        pod, merged_labels = extract_pod_and_labels(doc)
        check_pod_spec(
            where,
            pod,
            merged_labels,
            require_labels=False,
            require_run_as_group=False,
            require_pull_policy=False,
        )


def check_platform() -> None:
    ns_labels: dict[str, dict[str, Any]] = {}
    quotas: set[str] = set()
    limitranges: set[str] = set()

    for path in sorted(PLATFORM_DIR.glob("*.yaml")):
        for doc in load_docs(path):
            kind = doc.get("kind")
            meta = doc.get("metadata") or {}
            ns = meta.get("namespace")
            name = meta.get("name")
            if kind == "Namespace" and isinstance(name, str):
                ns_labels[name] = meta.get("labels") or {}
            elif kind == "ResourceQuota" and isinstance(ns, str):
                quotas.add(ns)
                hard = (doc.get("spec") or {}).get("hard") or {}
                for k in ("requests.cpu", "requests.memory", "limits.cpu", "limits.memory"):
                    if k not in hard:
                        err(f"{path.relative_to(ROOT)} ResourceQuota/{name} ({ns}): missing hard.{k}")
            elif kind == "LimitRange" and isinstance(ns, str):
                limitranges.add(ns)
                if not ((doc.get("spec") or {}).get("limits") or []):
                    err(f"{path.relative_to(ROOT)} LimitRange/{name} ({ns}): limits empty")

    for ns in sorted(APP_NAMESPACES | {"ns-infra"}):
        if ns not in ns_labels:
            err(f"00-platform: missing Namespace/{ns}")
            continue
        for key in ("team", "app.kubernetes.io/part-of"):
            if not ns_labels[ns].get(key):
                err(f"Namespace/{ns}: missing label {key}")
    for ns in sorted(APP_NAMESPACES):
        if ns not in quotas:
            err(f"Namespace/{ns}: missing ResourceQuota")
        if ns not in limitranges:
            err(f"Namespace/{ns}: missing LimitRange")


def check_overlays() -> None:
    for env in ("dev-desktop", "staging", "prod"):
        path = OVERLAY_DIR / env / "kustomization.yaml"
        if not path.is_file():
            err(f"missing overlay: {path.relative_to(ROOT)}")
            continue
        k = yaml.safe_load(path.read_text(encoding="utf-8")) or {}
        pairs: list[dict[str, Any]] = []
        if isinstance(k.get("commonLabels"), dict):
            pairs.append(k["commonLabels"])
        for item in k.get("labels") or []:
            if isinstance(item, dict) and isinstance(item.get("pairs"), dict):
                pairs.append(item["pairs"])
        merged: dict[str, Any] = {}
        for p in pairs:
            merged.update(p)
        for key in ("environment", "team"):
            if not merged.get(key):
                err(f"{path.relative_to(ROOT)}: missing cost label {key}")

        images = {
            item["name"]: item
            for item in (k.get("images") or [])
            if isinstance(item, dict) and item.get("name")
        }
        expected_images = BASE_IMAGES + ((TOOL_IMAGES + RUM_IMAGES) if env in ("staging", "prod") else ())
        for svc in expected_images:
            ref = f"ghcr.io/hqpush/{svc}"
            item = images.get(ref)
            if item is None:
                err(f"{path.relative_to(ROOT)}: images missing {ref}")
                continue
            tag = str(item.get("newTag") or "")
            if not tag:
                err(f"{path.relative_to(ROOT)}: {ref} missing newTag")
            if tag == "latest" or tag.endswith("-latest"):
                err(f"{path.relative_to(ROOT)}: {ref} uses mutable tag {tag!r}")

        resources = set(k.get("resources") or [])
        for required in ("../../00-platform", "../../20-workloads"):
            if required not in resources:
                err(f"{path.relative_to(ROOT)}: resources missing {required}")
        if env in ("staging", "prod"):
            for required in ("../../30-jobs", "../../50-edge"):
                if required not in resources:
                    err(f"{path.relative_to(ROOT)}: resources missing {required}")
            if not k.get("patches"):
                err(f"{path.relative_to(ROOT)}: missing patches")
        if env == "prod" and "../../40-stateful" not in resources:
            err(f"{path.relative_to(ROOT)}: resources missing ../../40-stateful")


def walk_secret_key_refs(obj: Any) -> Iterator[dict[str, Any]]:
    if isinstance(obj, dict):
        ref = obj.get("secretKeyRef")
        if isinstance(ref, dict):
            yield ref
        for value in obj.values():
            yield from walk_secret_key_refs(value)
    elif isinstance(obj, list):
        for item in obj:
            yield from walk_secret_key_refs(item)


def check_secret_key_refs() -> None:
    secrets: dict[tuple[str, str], set[str]] = {}
    external_secrets: dict[tuple[str, str], tuple[set[str], bool]] = {}
    all_docs: list[tuple[pathlib.Path, dict[str, Any]]] = []

    for path in sorted(K8S_DIR.rglob("*.yaml")):
        for doc in load_docs(path):
            all_docs.append((path, doc))
            kind = doc.get("kind")
            meta = doc.get("metadata") or {}
            ns = str(meta.get("namespace") or "<default>")
            name = str(meta.get("name") or "<unnamed>")
            if kind == "Secret":
                keys = set((doc.get("data") or {}).keys()) | set((doc.get("stringData") or {}).keys())
                secrets.setdefault((ns, name), set()).update(keys)
            elif kind == "ExternalSecret":
                spec = doc.get("spec") or {}
                target_name = str((spec.get("target") or {}).get("name") or name)
                keys = {
                    str(item["secretKey"])
                    for item in (spec.get("data") or [])
                    if isinstance(item, dict) and item.get("secretKey")
                }
                has_data_from = bool(spec.get("dataFrom"))
                external_secrets[(ns, target_name)] = (keys, has_data_from)

    for path, doc in all_docs:
        meta = doc.get("metadata") or {}
        ns = str(meta.get("namespace") or "<default>")
        name = str(meta.get("name") or "<unnamed>")
        kind = str(doc.get("kind") or "<unknown>")
        for ref in walk_secret_key_refs(doc):
            if ref.get("optional") is True:
                continue
            rname = str(ref.get("name") or "")
            rkey = str(ref.get("key") or "")
            if not rname or not rkey:
                err(f"{path.relative_to(ROOT)} {kind}/{ns}/{name}: secretKeyRef missing name or key")
                continue
            secret_keys = secrets.get((ns, rname))
            if secret_keys is not None and rkey in secret_keys:
                continue
            ext_info = external_secrets.get((ns, rname))
            if ext_info is not None:
                ext_keys, has_data_from = ext_info
                if rkey in ext_keys or has_data_from:
                    continue
            err(
                f"{path.relative_to(ROOT)} {kind}/{ns}/{name}: "
                f"secretKeyRef {rname}[{rkey}] not found in namespace {ns}"
            )


def main() -> int:
    check_workloads()
    check_jobs()
    check_obs_local()
    check_stateful()
    check_status_page()
    check_platform()
    check_overlays()
    check_secret_key_refs()
    if errors:
        for e in errors:
            print(f"ERROR: {e}", file=sys.stderr)
        print(f"K8s hardening check failed: {len(errors)} issue(s)", file=sys.stderr)
        return 1
    print(
        "OK: K8s hardening, labels, overlays, and secretKeyRef checks passed "
        "(00-platform, 20-workloads, 30-jobs, 40-stateful, 40-obs-local, 50-edge, overlays)."
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())

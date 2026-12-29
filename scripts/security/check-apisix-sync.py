#!/usr/bin/env python3
"""Verify APISIX Compose standalone config and K8s ApisixRoute/ApisixUpstream configs stay in sync.

Checks:
1. No 429 in passive unhealthy healthchecks (Compose or K8s).
2. No /ai/* short-path routes (must use /api/v1/ai/*).
3. No /api/v1/auth/ws-token route (must use /api/v1/auth/ws-ticket).
4. Core route URIs, methods, JWT auth requirement, and upstream retry semantics match between Compose and K8s.
5. Matching upstream names agree on retry count between Compose and K8s.
"""
from __future__ import annotations

import pathlib
import sys
from typing import Any

import yaml

ROOT = pathlib.Path(__file__).resolve().parents[2]
COMPOSE_FILE = ROOT / "deploy/apisix/apisix.yaml"
K8S_ROUTES_DIR = ROOT / "deploy/k8s/50-edge/routes"
K8S_UPSTREAMS_FILE = ROOT / "deploy/k8s/50-edge/apisix-upstreams.yaml"

FORBIDDEN_PATHS = {"/ai", "/ai/*", "/api/v1/auth/ws-token"}


def load_yaml_docs(path: pathlib.Path) -> list[dict[str, Any]]:
    with path.open(encoding="utf-8") as fh:
        return [d for d in yaml.safe_load_all(fh) if isinstance(d, dict)]


def check_forbidden_path(errors: list[str], source: str, uri: str) -> None:
    if uri in FORBIDDEN_PATHS or uri.startswith("/ai/"):
        errors.append(f"{source}: forbidden route path {uri!r}")


def check_passive_429(errors: list[str], source: str, checks: dict[str, Any]) -> None:
    passive = checks.get("passive") or {}
    unhealthy = passive.get("unhealthy") or {}
    statuses = unhealthy.get("http_statuses") or unhealthy.get("httpStatuses") or []
    if 429 in statuses or "429" in [str(s) for s in statuses]:
        errors.append(f"{source}: passive unhealthy healthcheck must not include 429 (got {statuses})")


def parse_compose(errors: list[str]) -> tuple[dict[str, int], dict[tuple[str, tuple[str, ...]], dict[str, Any]]]:
    data = yaml.safe_load(COMPOSE_FILE.read_text(encoding="utf-8")) or {}
    upstreams: dict[str, int] = {}
    for up in data.get("upstreams") or []:
        uid = str(up.get("id") or up.get("name") or "<unnamed>")
        retries = up.get("retries")
        if isinstance(retries, int):
            upstreams[uid] = retries
        checks = up.get("checks") or {}
        if isinstance(checks, dict):
            check_passive_429(errors, f"compose upstream[{uid}]", checks)

    plugin_configs: dict[str, dict[str, Any]] = {}
    for pc in data.get("plugin_configs") or []:
        pid = str(pc.get("id") or "")
        if pid:
            plugin_configs[pid] = pc.get("plugins") or {}

    routes: dict[tuple[str, tuple[str, ...]], dict[str, Any]] = {}
    for route in data.get("routes") or []:
        rname = str(route.get("name") or "<unnamed>")
        uris: list[str] = []
        if route.get("uri"):
            uris.append(str(route["uri"]))
        for u in route.get("uris") or []:
            uris.append(str(u))
        methods = tuple(sorted(str(m).upper() for m in (route.get("methods") or [])))
        pc_id = str(route.get("plugin_config_id") or "")
        plugins = {**plugin_configs.get(pc_id, {}), **(route.get("plugins") or {})}
        has_jwt = "jwt-auth" in plugins
        has_deny_403 = ((plugins.get("fault-injection") or {}).get("abort") or {}).get("http_status") == 403
        up_id = str(route.get("upstream_id") or "")
        retries = upstreams.get(up_id)
        for uri in uris:
            check_forbidden_path(errors, f"compose route[{rname}]", uri)
            routes[(uri, methods)] = {
                "name": rname,
                "jwt": has_jwt,
                "deny_403": has_deny_403,
                "retries": retries,
                "upstream": up_id,
            }
    return upstreams, routes


def parse_k8s(errors: list[str]) -> tuple[dict[str, int], dict[tuple[str, tuple[str, ...]], dict[str, Any]]]:
    upstreams: dict[str, int] = {}
    for doc in load_yaml_docs(K8S_UPSTREAMS_FILE):
        if doc.get("kind") != "ApisixUpstream":
            continue
        meta = doc.get("metadata") or {}
        name = str(meta.get("name") or "<unnamed>")
        spec = doc.get("spec") or {}
        retries = spec.get("retries")
        if isinstance(retries, int):
            upstreams[name] = retries
        hc = spec.get("healthCheck") or {}
        if isinstance(hc, dict):
            check_passive_429(errors, f"k8s ApisixUpstream[{name}]", hc)

    routes: dict[tuple[str, tuple[str, ...]], dict[str, Any]] = {}
    for path in sorted(K8S_ROUTES_DIR.glob("*.yaml")):
        for doc in load_yaml_docs(path):
            if doc.get("kind") != "ApisixRoute":
                continue
            rdoc_name = str((doc.get("metadata") or {}).get("name") or "<unnamed>")
            for rule in (doc.get("spec") or {}).get("http") or []:
                rule_name = str(rule.get("name") or rdoc_name)
                match = rule.get("match") or {}
                paths = [str(p) for p in (match.get("paths") or [])]
                methods = tuple(sorted(str(m).upper() for m in (match.get("methods") or [])))
                auth = rule.get("authentication") or {}
                has_jwt = bool(auth.get("enable")) and str(auth.get("type")) == "jwtAuth"
                has_deny_403 = False
                for pl in rule.get("plugins") or []:
                    if pl.get("name") == "fault-injection" and pl.get("enable", True):
                        abort = (pl.get("config") or {}).get("abort") or {}
                        if abort.get("http_status") == 403:
                            has_deny_403 = True
                backends = rule.get("backends") or []
                svc_name = str(backends[0].get("serviceName") or "") if backends else ""
                retries = upstreams.get(svc_name)
                for uri in paths:
                    check_forbidden_path(errors, f"k8s ApisixRoute[{rule_name}]", uri)
                    routes[(uri, methods)] = {
                        "name": rule_name,
                        "jwt": has_jwt,
                        "deny_403": has_deny_403,
                        "retries": retries,
                        "upstream": svc_name,
                    }
    return upstreams, routes


def main() -> int:
    errors: list[str] = []
    c_upstreams, c_routes = parse_compose(errors)
    k_upstreams, k_routes = parse_k8s(errors)

    common_upstreams = sorted(set(c_upstreams) & set(k_upstreams))
    for name in common_upstreams:
        if c_upstreams[name] != k_upstreams[name]:
            errors.append(
                f"upstream[{name}] retries mismatch: compose={c_upstreams[name]} vs k8s={k_upstreams[name]}"
            )

    all_keys = sorted(set(c_routes) | set(k_routes))
    for key in all_keys:
        uri, methods = key
        m_label = f" {list(methods)}" if methods else ""
        if key not in c_routes:
            errors.append(f"route {uri}{m_label}: present in K8s ({k_routes[key]['name']}) but missing in Compose")
            continue
        if key not in k_routes:
            errors.append(f"route {uri}{m_label}: present in Compose ({c_routes[key]['name']}) but missing in K8s")
            continue
        cr = c_routes[key]
        kr = k_routes[key]
        if cr["jwt"] != kr["jwt"]:
            errors.append(f"route {uri}{m_label}: JWT auth mismatch compose={cr['jwt']} vs k8s={kr['jwt']}")
        if cr["deny_403"] != kr["deny_403"]:
            errors.append(
                f"route {uri}{m_label}: deny_403 mismatch compose={cr['deny_403']} vs k8s={kr['deny_403']}"
            )
        if not cr["deny_403"] and cr["retries"] != kr["retries"]:
            errors.append(
                f"route {uri}{m_label}: upstream retries mismatch compose={cr['retries']} ({cr['upstream']}) "
                f"vs k8s={kr['retries']} ({kr['upstream']})"
            )

    if errors:
        print(f"ERROR: APISIX sync check failed ({len(errors)} issue(s)):", file=sys.stderr)
        for err in errors:
            print(f"  {err}", file=sys.stderr)
        return 1

    print(
        f"OK: APISIX Compose/K8s sync verified ({len(all_keys)} routes, {len(common_upstreams)} upstreams, "
        "0 passive 429, 0 forbidden paths)."
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

#!/usr/bin/env bash
# 维护模式开关（状态页公告 + APISIX 维护跳转路由）。
# 用法：
#   deploy/status-page/toggle-maintenance.sh --on [--message "升级维护中，预计 30 分钟"] [--dry-run]
#   deploy/status-page/toggle-maintenance.sh --off [--dry-run]
#   deploy/status-page/toggle-maintenance.sh --status
# 环境变量：NAMESPACE(ns-web) KUBECTL(kubectl) ROUTE_FILE(deploy/k8s/50-edge/maintenance-route.yaml)
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
NAMESPACE="${NAMESPACE:-ns-web}"
KUBECTL="${KUBECTL:-kubectl}"
ROUTE_FILE="${ROUTE_FILE:-$ROOT_DIR/deploy/k8s/50-edge/maintenance-route.yaml}"
ACTION=""
MESSAGE=""
DRY_RUN=0

usage() {
  cat <<'EOF'
Usage: deploy/status-page/toggle-maintenance.sh --on|--off|--status [options]
  --on                 Enable maintenance mode (patch ConfigMap + apply redirect route)
  --off                Disable maintenance mode (patch ConfigMap + delete redirect route)
  --status             Show current maintenance ConfigMap and redirect route state
  --message "<text>"   Announcement shown on status/maintenance pages (with --on)
  --dry-run            Print kubectl commands without executing
  -h, --help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --on) ACTION="on"; shift ;;
    --off) ACTION="off"; shift ;;
    --status) ACTION="status"; shift ;;
    --message) MESSAGE="${2:-}"; shift 2 ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done
[ -n "$ACTION" ] || { usage >&2; exit 2; }

run() {
  if [ "$DRY_RUN" = "1" ]; then
    printf '[dry-run] '
    printf '%q ' "$@"
    printf '\n'
  else
    "$@"
  fi
}

escape_json() {
  printf '%s' "$1" | tr '\n' ' ' | sed 's/\\/\\\\/g; s/"/\\"/g'
}

case "$ACTION" in
  status)
    run "$KUBECTL" -n "$NAMESPACE" get configmap maintenance-mode -o yaml
    run "$KUBECTL" -n "$NAMESPACE" get apisixroute maintenance-redirect -o wide --ignore-not-found || true
    ;;
  on)
    [ -n "$MESSAGE" ] || MESSAGE="系统维护中，请稍后重试。"
    patch="{\"data\":{\"maintenance\":\"true\",\"message\":\"$(escape_json "$MESSAGE")\"}}"
    run "$KUBECTL" -n "$NAMESPACE" patch configmap maintenance-mode --type merge -p "$patch"
    [ -f "$ROUTE_FILE" ] || { echo "route file not found: $ROUTE_FILE" >&2; exit 1; }
    run "$KUBECTL" apply -f "$ROUTE_FILE"
    echo "maintenance mode: ON (route=$(basename "$ROUTE_FILE"), ns=$NAMESPACE)"
    ;;
  off)
    patch='{"data":{"maintenance":"false","message":"所有系统运行正常。"}}'
    run "$KUBECTL" -n "$NAMESPACE" patch configmap maintenance-mode --type merge -p "$patch"
    run "$KUBECTL" -n "$NAMESPACE" delete apisixroute maintenance-redirect --ignore-not-found
    echo "maintenance mode: OFF (ns=$NAMESPACE)"
    ;;
esac

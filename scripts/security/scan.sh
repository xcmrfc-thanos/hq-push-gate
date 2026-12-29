#!/usr/bin/env bash
# Trivy vulnerability and secret scan for container images and filesystems.
# Usage:
#   scripts/security/scan.sh [--image IMAGE | --fs PATH] [--severity HIGH,CRITICAL]
#                            [--format table|json|sarif] [--output FILE] [--exit-code N] [-h|--help]
set -euo pipefail

TRIVY_BIN="${TRIVY_BIN:-trivy}"
TRIVY_VERSION="${TRIVY_VERSION:-0.58.1}"

TARGET_KIND="fs"
TARGET="."
SEVERITY="HIGH,CRITICAL"
FORMAT="table"
OUTPUT=""
EXIT_CODE="0"
IGNORE_UNFIXED="true"

usage() {
  sed -n '2,5p' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --image) TARGET_KIND="image"; TARGET="${2:?--image requires an image name}"; shift 2 ;;
    --fs) TARGET_KIND="fs"; TARGET="${2:?--fs requires a path}"; shift 2 ;;
    --severity) SEVERITY="${2:?--severity requires a value}"; shift 2 ;;
    --format) FORMAT="${2:?--format requires a value}"; shift 2 ;;
    --output) OUTPUT="${2:?--output requires a file path}"; shift 2 ;;
    --exit-code) EXIT_CODE="${2:?--exit-code requires a value}"; shift 2 ;;
    --ignore-unfixed) IGNORE_UNFIXED="true"; shift ;;
    --include-unfixed) IGNORE_UNFIXED="false"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if ! command -v "$TRIVY_BIN" >/dev/null 2>&1; then
  cat >&2 <<EOF
ERROR: trivy ($TRIVY_BIN) not found. Install Trivy v${TRIVY_VERSION} or set TRIVY_BIN.
See docs/ops/security/supply-chain.md
EOF
  exit 127
fi

args=("$TARGET_KIND" "--severity" "$SEVERITY" "--format" "$FORMAT" "--exit-code" "$EXIT_CODE")
if [ "$IGNORE_UNFIXED" = "true" ]; then
  args+=("--ignore-unfixed")
fi
if [ "$TARGET_KIND" = "fs" ]; then
  args+=("--scanners" "vuln,secret")
fi
if [ -n "$OUTPUT" ]; then
  mkdir -p "$(dirname "$OUTPUT")"
  args+=("--output" "$OUTPUT")
fi
args+=("$TARGET")

echo "[scan.sh] trivy ${args[*]}" >&2
"$TRIVY_BIN" "${args[@]}"
if [ -n "$OUTPUT" ]; then
  echo "[scan.sh] report written to $OUTPUT" >&2
fi

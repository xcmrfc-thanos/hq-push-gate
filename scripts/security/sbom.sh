#!/usr/bin/env bash
# Generate CycloneDX/SPDX SBOM using syft, falling back to trivy (fs/image).
# Usage:
#   scripts/security/sbom.sh [--image IMAGE | --dir PATH] [--format cyclonedx-json|spdx-json]
#                            [--output FILE] [-h|--help]
set -euo pipefail

SYFT_BIN="${SYFT_BIN:-syft}"
TRIVY_BIN="${TRIVY_BIN:-trivy}"
SYFT_VERSION="${SYFT_VERSION:-1.18.1}"

TARGET_KIND="dir"
TARGET="."
FORMAT="cyclonedx-json"
OUTPUT=""

usage() {
  sed -n '2,5p' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --image) TARGET_KIND="image"; TARGET="${2:?--image requires an image name}"; shift 2 ;;
    --dir) TARGET_KIND="dir"; TARGET="${2:?--dir requires a path}"; shift 2 ;;
    --format) FORMAT="${2:?--format requires a value}"; shift 2 ;;
    --output) OUTPUT="${2:?--output requires a file path}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

case "$FORMAT" in
  cyclonedx-json|spdx-json) ;;
  *) echo "ERROR: unsupported --format: $FORMAT (expected cyclonedx-json|spdx-json)" >&2; exit 2 ;;
esac

if [ -n "$OUTPUT" ]; then
  mkdir -p "$(dirname "$OUTPUT")"
fi

if command -v "$SYFT_BIN" >/dev/null 2>&1; then
  args=("$TARGET" "-o" "$FORMAT")
  if [ "$TARGET_KIND" = "dir" ]; then
    args=("dir:${TARGET}" "-o" "$FORMAT")
  fi
  if [ -n "$OUTPUT" ]; then
    args+=("--file" "$OUTPUT")
  fi
  echo "[sbom.sh] syft ${args[*]}" >&2
  "$SYFT_BIN" "${args[@]}"
  exit 0
fi

if command -v "$TRIVY_BIN" >/dev/null 2>&1; then
  trivy_kind="fs"
  [ "$TARGET_KIND" = "image" ] && trivy_kind="image"
  trivy_fmt="cyclonedx"
  [ "$FORMAT" = "spdx-json" ] && trivy_fmt="spdx-json"
  args=("$trivy_kind" "--format" "$trivy_fmt")
  if [ -n "$OUTPUT" ]; then
    args+=("--output" "$OUTPUT")
  fi
  args+=("$TARGET")
  echo "[sbom.sh] syft missing, falling back to trivy: trivy ${args[*]}" >&2
  "$TRIVY_BIN" "${args[@]}"
  exit 0
fi

cat >&2 <<EOF
ERROR: neither syft ($SYFT_BIN) nor trivy ($TRIVY_BIN) found.
Install Syft v${SYFT_VERSION} or set SYFT_BIN/TRIVY_BIN. See docs/ops/security/supply-chain.md
EOF
exit 127

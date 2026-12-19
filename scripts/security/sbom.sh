#!/usr/bin/env bash
# 生成 CycloneDX/SPDX SBOM（优先 syft，缺失时回退 trivy；两者都缺失则 fail-safe 报错退出）。
# 用法：
#   scripts/security/sbom.sh [--image IMAGE | --dir PATH] [--format cyclonedx-json|spdx-json]
#                            [--output FILE]
# 默认：--dir . --format cyclonedx-json，输出到 stdout。可用 SYFT_BIN/TRIVY_BIN 覆盖二进制路径。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SYFT_BIN="${SYFT_BIN:-syft}"
TRIVY_BIN="${TRIVY_BIN:-trivy}"
SYFT_VERSION="${SYFT_VERSION:-1.18.1}"

TARGET_KIND="dir"
TARGET="."
FORMAT="cyclonedx-json"
OUTPUT=""

usage() {
  sed -n '2,7p' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --image) TARGET_KIND="image"; TARGET="${2:?--image 需要镜像名}"; shift 2 ;;
    --dir) TARGET_KIND="dir"; TARGET="${2:?--dir 需要路径}"; shift 2 ;;
    --format) FORMAT="${2:?}"; shift 2 ;;
    --output) OUTPUT="${2:?}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数：$1" >&2; usage >&2; exit 2 ;;
  esac
done

case "$FORMAT" in
  cyclonedx-json|spdx-json) ;;
  *) echo "ERROR: 不支持的 --format：$FORMAT（可选 cyclonedx-json|spdx-json）" >&2; exit 2 ;;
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
  trivy_fmt="cyclonedx"
  [ "$FORMAT" = "spdx-json" ] && trivy_fmt="spdx-json"
  args=("$TARGET_KIND" "--format" "$trivy_fmt")
  if [ -n "$OUTPUT" ]; then
    args+=("--output" "$OUTPUT")
  fi
  args+=("$TARGET")
  echo "[sbom.sh] syft 缺失，回退 trivy：trivy ${args[*]}" >&2
  "$TRIVY_BIN" "${args[@]}"
  exit 0
fi

cat >&2 <<EOF
ERROR: 未找到 syft（$SYFT_BIN）或 trivy（$TRIVY_BIN）。请安装 Syft v${SYFT_VERSION}：
  macOS:  brew install syft
  Linux:  https://github.com/anchore/syft/releases/tag/v${SYFT_VERSION}
或设置 SYFT_BIN/TRIVY_BIN。详见 docs/ops/supply-chain.md
EOF
exit 127

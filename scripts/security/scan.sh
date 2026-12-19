#!/usr/bin/env bash
# Trivy 镜像/文件系统漏洞与密钥扫描（CI 与本地统一入口，fail-safe：工具缺失时明确报错退出）。
# 用法：
#   scripts/security/scan.sh [--image IMAGE | --fs PATH] [--severity HIGH,CRITICAL]
#                            [--format table|json|sarif] [--output FILE] [--exit-code N]
# 默认：扫描当前仓库文件系统，severity=HIGH,CRITICAL，format=table，exit-code=0（仅报告）。
# 需要阻断时传 --exit-code 1。可用 TRIVY_BIN 指定 trivy 可执行文件。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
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
  sed -n '2,8p' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --image) TARGET_KIND="image"; TARGET="${2:?--image 需要镜像名}"; shift 2 ;;
    --fs) TARGET_KIND="fs"; TARGET="${2:?--fs 需要路径}"; shift 2 ;;
    --severity) SEVERITY="${2:?}"; shift 2 ;;
    --format) FORMAT="${2:?}"; shift 2 ;;
    --output) OUTPUT="${2:?}"; shift 2 ;;
    --exit-code) EXIT_CODE="${2:?}"; shift 2 ;;
    --ignore-unfixed) IGNORE_UNFIXED="true"; shift ;;
    --include-unfixed) IGNORE_UNFIXED="false"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数：$1" >&2; usage >&2; exit 2 ;;
  esac
done

if ! command -v "$TRIVY_BIN" >/dev/null 2>&1; then
  cat >&2 <<EOF
ERROR: 未找到 trivy（$TRIVY_BIN）。请安装 Trivy v${TRIVY_VERSION}：
  macOS:  brew install trivy
  Linux:  https://github.com/aquasecurity/trivy/releases/tag/v${TRIVY_VERSION}
或设置 TRIVY_BIN 指向本地二进制。详见 docs/ops/supply-chain.md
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
  echo "[scan.sh] 报告已写入 $OUTPUT" >&2
fi

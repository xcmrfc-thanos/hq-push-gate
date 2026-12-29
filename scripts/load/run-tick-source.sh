#!/usr/bin/env bash
# 运行内建 tick-source 模拟源（scripts/bench/tick-source，向 hq-gateway /ingest/ticks 批量灌 tick）。
# 用法：
#   scripts/load/run-tick-source.sh [--rate 1000] [--duration 60] [--gateway-url http://127.0.0.1:23021]
#                                   [--symbols 20] [--batch-size 100] [--markets A_SHARE] [--output FILE]
# 说明：对应 docs/ops/runbooks/load-test.md；--duration 0 表示持续运行直到 Ctrl-C。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

RATE="1000"
DURATION="60"
GATEWAY_URL="http://127.0.0.1:23021"
SYMBOLS="20"
BATCH_SIZE="100"
MARKETS="A_SHARE"
OUTPUT=""

usage() {
  sed -n '2,8p' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --rate) RATE="${2:?}"; shift 2 ;;
    --duration) DURATION="${2:?}"; shift 2 ;;
    --gateway-url) GATEWAY_URL="${2:?}"; shift 2 ;;
    --symbols) SYMBOLS="${2:?}"; shift 2 ;;
    --batch-size) BATCH_SIZE="${2:?}"; shift 2 ;;
    --markets) MARKETS="${2:?}"; shift 2 ;;
    --output) OUTPUT="${2:?}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数：$1" >&2; usage >&2; exit 2 ;;
  esac
done

export TICK_SOURCE_RATE="$RATE"
export TICK_SOURCE_DURATION="$DURATION"
export TICK_SOURCE_GATEWAY_URL="$GATEWAY_URL"
export TICK_SOURCE_SYMBOLS="$SYMBOLS"
export TICK_SOURCE_BATCH_SIZE="$BATCH_SIZE"
export TICK_SOURCE_MARKETS="$MARKETS"

echo "[run-tick-source] rate=${RATE}/s duration=${DURATION}s gateway=${GATEWAY_URL} symbols=${SYMBOLS} batch=${BATCH_SIZE}" >&2
if [ -n "$OUTPUT" ]; then
  mkdir -p "$(dirname "$OUTPUT")"
  go run ./scripts/bench/tick-source/cmd/tick-source 2>&1 | tee "$OUTPUT"
else
  go run ./scripts/bench/tick-source/cmd/tick-source
fi

#!/usr/bin/env bash
# 运行内建 ws-bench 压测客户端（scripts/bench/ws-bench，建立 WS 连接并订阅行情/告警）。
# 用法：
#   scripts/load/run-ws-bench.sh [--addr ws://127.0.0.1:23024/ws] [--users 300] [--symbols 5]
#                                [--duration 40s] [--secret dev-jwt-secret] [--token dev-token-]
#                                [--channels "kline@1m,quote@3s"] [--output FILE]
# 说明：对应 docs/05 S3/S3b；--users 为并发连接数，多实例/多源 IP 需在 K8s 侧按 pod 拆分（见 docs/ops/load-test.md）。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

ADDR="ws://127.0.0.1:23024/ws"
USERS="300"
SYMBOLS="5"
DURATION="40s"
SECRET="dev-jwt-secret"
TOKEN="dev-token-"
CHANNELS=""
OUTPUT=""

usage() {
  sed -n '2,8p' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --addr) ADDR="${2:?}"; shift 2 ;;
    --users) USERS="${2:?}"; shift 2 ;;
    --symbols) SYMBOLS="${2:?}"; shift 2 ;;
    --duration) DURATION="${2:?}"; shift 2 ;;
    --secret) SECRET="${2:?}"; shift 2 ;;
    --token) TOKEN="${2:?}"; shift 2 ;;
    --channels) CHANNELS="${2:?}"; shift 2 ;;
    --output) OUTPUT="${2:?}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数：$1" >&2; usage >&2; exit 2 ;;
  esac
done

args=(run ./scripts/bench/ws-bench/cmd/ws-bench
  -addr "$ADDR" -users "$USERS" -symbols "$SYMBOLS" -duration "$DURATION"
  -token "$TOKEN")
if [ -n "$SECRET" ]; then
  args+=(-secret "$SECRET")
fi
if [ -n "$CHANNELS" ]; then
  args+=(-channels "$CHANNELS")
fi

echo "[run-ws-bench] addr=${ADDR} users=${USERS} symbols=${SYMBOLS} duration=${DURATION}" >&2
if [ -n "$OUTPUT" ]; then
  mkdir -p "$(dirname "$OUTPUT")"
  go "${args[@]}" 2>&1 | tee "$OUTPUT"
else
  go "${args[@]}"
fi

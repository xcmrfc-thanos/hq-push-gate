#!/usr/bin/env bash
# Sync shared protobuf contracts into consuming modules.
# Usage: scripts/sync-proto.sh [-h|--help]
set -euo pipefail

if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
  sed -n '2,3p' "$0"
  exit 0
fi

cd "$(dirname "$0")/.."
cp proto/hq/v1/*.proto services/flink/src/main/proto/hq/v1/
echo "protos synced to services/flink/src/main/proto"

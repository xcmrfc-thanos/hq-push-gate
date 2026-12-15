#!/usr/bin/env bash
# 迁移治理（docs/12 §1.1 #17 / ADR-043 PostgreSQL 18）：
# 顺序应用 migrations/postgres/V*.sql 并登记 schema_migrations，幂等可重复执行。
# compose 首启经 docker-entrypoint-initdb.d 建库后，其后的增量迁移统一用本脚本。
# 用法：PGPASSWORD=... [PGHOST=...] [PGPORT=...] [PGUSER=...] [PGDATABASE=...] scripts/migrate/apply.sh [--base N]
#   --base N：V1~VN 已由 initdb/旧数据卷建立，仅登记不执行（N 取最后已应用版本号）。
# 凭据只从环境变量读取，脚本零默认密码字面量。
set -euo pipefail

PGHOST="${PGHOST:-${HQ_PG_HOST:-127.0.0.1}}"
PGPORT="${PGPORT:-${HQ_PG_PORT:-23001}}"
PGUSER="${PGUSER:-${HQ_PG_USER:-hqpush}}"
PGPASSWORD="${PGPASSWORD:-${HQ_PG_PASSWORD:-}}"
: "${PGPASSWORD:?PGPASSWORD (or HQ_PG_PASSWORD) required}"
PGDATABASE="${PGDATABASE:-${HQ_PG_DB:-hqpush}}"
PSQL_BIN="${PSQL_BIN:-psql}"
DIR="$(cd "$(dirname "$0")/../.." && pwd)/migrations/postgres"

export PGHOST PGPORT PGUSER PGPASSWORD PGDATABASE

BASE=0
while [ $# -gt 0 ]; do
  case "$1" in
    --base) BASE="${2:-0}"; shift 2 ;;
    *) shift ;;
  esac
done

# docker exec 必须带 -i 才能把 stdin（SQL 文件）传进容器；无 -i 时会静默空读
case "$PSQL_BIN" in
  docker\ exec*) PSQL_BIN="${PSQL_BIN/docker exec/docker exec -i}" ;;
esac

p() { $PSQL_BIN -v ON_ERROR_STOP=1 -Atq "$@"; }

p -c "CREATE TABLE IF NOT EXISTS schema_migrations (
  version    VARCHAR(64) PRIMARY KEY,
  applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
)"

# vnum 从 V{n}__slug.sql 提取版本号；非标准命名解析失败回退 -1（必须执行）
vnum() { n="$(echo "$1" | sed -E 's/^V([0-9]+)__.*/\1/')"; case "$n" in ''|*[!0-9]*) echo -1 ;; *) echo "$n" ;; esac; }

applied=0 skipped=0
for f in $(ls "$DIR"/V*.sql 2>/dev/null | sort -t'V' -k2 -n); do
  [ -e "$f" ] || { echo "no migration files under $DIR"; exit 0; }
  name="$(basename "$f")"
  if [ "$(p -c "SELECT COUNT(*) FROM schema_migrations WHERE version='${name}'")" != "0" ]; then
    skipped=$((skipped + 1))
    continue
  fi
  n="$(vnum "$name")"
  if [ "$BASE" -gt 0 ] && [ "$n" -ge 0 ] && [ "$n" -le "$BASE" ]; then
    p -c "INSERT INTO schema_migrations(version) VALUES('${name}') ON CONFLICT (version) DO NOTHING"
    echo "skip(base<=$BASE) $name"
    skipped=$((skipped + 1))
    continue
  fi
  echo "applying $name"
  p < "$f"
  p -c "INSERT INTO schema_migrations(version) VALUES('${name}') ON CONFLICT (version) DO NOTHING"
  applied=$((applied + 1))
done
echo "migrate done: applied=$applied skipped=$skipped"

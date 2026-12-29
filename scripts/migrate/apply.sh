#!/usr/bin/env bash
# 数据库版本化迁移入口（PostgreSQL 18 + ClickHouse，详参 docs/ops/deploy/migrations.md）：
# - 按数值版本号升序应用 migrations/postgres/V*.sql 与 migrations/clickhouse/V*.sql；
# - 支持 --status（查看状态）、--verify（校验完整性）、--dry-run（预览）、--base N（基线登记）、
#   --no-transaction（仅 PG 在线 DDL 使用）；
# - 具体执行器拆分至 scripts/migrate/lib/{pg.sh,ck.sh,ck_exec.py}。
#
# 环境变量（凭据零默认密码字面量）：
#   PG: PGHOST/HQ_PG_HOST(127.0.0.1) PGPORT/HQ_PG_PORT(23001) PGUSER/HQ_PG_USER(hqpush)
#       PGPASSWORD/HQ_PG_PASSWORD(必填) PGDATABASE/HQ_PG_DB(hqpush) PSQL_BIN(psql)
#   CK: CH_URL(http://127.0.0.1:23004) CH_USER(hqpush) CH_PASSWORD(可空，仍显式发送 Basic Auth)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
TARGET="pg"
MODE="apply" # apply | status | verify | dry-run
BASE=0
NO_TRANSACTION=0
PG_LOCK_KEY="${PG_LOCK_KEY:-724501001}"

usage() {
  cat <<'EOF'
Usage: scripts/migrate/apply.sh [options]
  --target pg|ck|all   Target database (default: pg)
  --status             Print applied/pending/checksum status without mutating
  --verify             Verify SHA-256 checksums of all applied migrations
  --dry-run            Preview pending migrations without executing
  --base N             Record V1..VN as baseline without executing
  --no-transaction     PG only: run migrations without per-file transaction (for CONCURRENTLY)
  -h, --help           Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --target)         TARGET="${2:-pg}"; shift 2 ;;
    --status)         MODE="status"; shift ;;
    --verify)         MODE="verify"; shift ;;
    --dry-run)        MODE="dry-run"; shift ;;
    --base)           BASE="${2:-0}"; shift 2 ;;
    --no-transaction) NO_TRANSACTION=1; shift ;;
    -h|--help)        usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

case "$TARGET" in
  pg|ck|all) ;;
  *) echo "invalid --target: $TARGET (expected pg|ck|all)" >&2; exit 2 ;;
esac

case "$BASE" in
  ''|*[!0-9]*) echo "invalid --base: $BASE (expected non-negative integer)" >&2; exit 2 ;;
esac

# 跨平台 SHA-256（Linux sha256sum / macOS shasum）
sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

# 从 V{n}__{slug}.sql 提取数值版本号；非法命名返回 -1
vnum() {
  local n
  n="$(echo "$1" | sed -E 's/^V([0-9]+)__.*/\1/')"
  case "$n" in ''|*[!0-9]*) echo -1 ;; *) echo "$n" ;; esac
}

# 收集并校验迁移文件：严格命名 V{n}__{slug}.sql，按数值升序，拒绝重复版本号
list_sql_files() {
  local dir="$1"
  local bad=0
  local files
  files="$(find "$dir" -maxdepth 1 -type f -name 'V*.sql' 2>/dev/null | sort || true)"
  if [ -z "$files" ]; then
    echo "[migrate] no V*.sql files in $dir" >&2
    return 1
  fi
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local base n
    base="$(basename "$f")"
    if ! echo "$base" | grep -Eq '^V[0-9]+__[a-z0-9_]+\.sql$'; then
      echo "[migrate] invalid migration filename: $base (expected V<num>__<lower_slug>.sql)" >&2
      bad=1
    fi
    n="$(vnum "$base")"
    if [ "$n" -lt 1 ]; then
      echo "[migrate] invalid migration version: $base" >&2
      bad=1
    fi
  done <<EOF
$files
EOF
  [ "$bad" -eq 0 ] || return 1

  local sorted dup
  sorted="$(
    printf '%s\n' "$files" | while IFS= read -r f; do
      [ -n "$f" ] || continue
      printf '%010d\t%s\n' "$(vnum "$(basename "$f")")" "$f"
    done | sort -t "$(printf '\t')" -k1,1n -k2,2
  )"
  dup="$(printf '%s\n' "$sorted" | cut -f1 | uniq -d | head -5)"
  if [ -n "$dup" ]; then
    echo "[migrate] duplicate migration version number(s) in $dir:" >&2
    printf '%s\n' "$sorted" | awk -F '\t' '{print $1" "$2}' >&2
    return 1
  fi
  printf '%s\n' "$sorted" | cut -f2-
}

# shellcheck source=lib/pg.sh
source "$SCRIPT_DIR/lib/pg.sh"
# shellcheck source=lib/ck.sh
source "$SCRIPT_DIR/lib/ck.sh"

if [ "$TARGET" = "pg" ] || [ "$TARGET" = "all" ]; then
  run_pg
fi
if [ "$TARGET" = "ck" ] || [ "$TARGET" = "all" ]; then
  run_ck
fi

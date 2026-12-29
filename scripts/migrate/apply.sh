#!/usr/bin/env bash
# 数据库版本化迁移入口（PostgreSQL 18 + ClickHouse，详参 docs/ops/deploy/migrations.md）：
# - 按 4 位零填充数值版本号升序应用 migrations/postgres/0001_<slug>.sql 与 migrations/clickhouse/0001_<slug>.sql；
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
_MIGRATE_TMPDIR=""

cleanup_migrate_tmpdir() {
  if [ -n "${_MIGRATE_TMPDIR:-}" ]; then
    rm -rf "$_MIGRATE_TMPDIR"
    _MIGRATE_TMPDIR=""
  fi
}
trap cleanup_migrate_tmpdir EXIT INT TERM

usage() {
  cat <<'EOF'
Usage: scripts/migrate/apply.sh [options]
  --target pg|ck|all   Target database (default: pg)
  --status             Print applied/pending/checksum status without mutating
  --verify             Verify SHA-256 checksums of all applied migrations
  --dry-run            Preview pending migrations without executing
  --base N             Record 0001..N as baseline without executing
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
  *) BASE="$((10#$BASE))" ;;
esac

case "$PG_LOCK_KEY" in
  ''|*[!0-9]*) echo "invalid PG_LOCK_KEY: $PG_LOCK_KEY (expected non-negative integer)" >&2; exit 2 ;;
esac

# 跨平台 SHA-256（Linux sha256sum / macOS shasum）
sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

# 从 0001_{slug}.sql 提取十进制版本号（强制 10# 避免 0008/0009 八进制错误）；非法命名返回 -1
vnum() {
  local base="$1"
  if [[ "$base" =~ ^([0-9]{4})_([a-z0-9_]+)\.sql$ ]]; then
    local raw="${BASH_REMATCH[1]}"
    echo "$((10#$raw))"
  else
    echo -1
  fi
}

# 校验迁移文件名与 SHA-256 摘要，防止非法标识符进入 SQL
validate_mig_record() {
  local name="$1" sum="$2"
  if [[ ! "$name" =~ ^([0-9]{4})_([a-z0-9_]+)\.sql$ ]]; then
    echo "[migrate] invalid migration filename: $name" >&2
    return 1
  fi
  if [[ ! "$sum" =~ ^[0-9a-f]{64}$ ]]; then
    echo "[migrate] invalid migration checksum for $name" >&2
    return 1
  fi
}

# 收集并校验迁移文件：严格命名 0001_{slug}.sql，版本号 >= 1 且从 0001 连续递增
list_sql_files() {
  local dir="$1"
  local bad=0
  local files
  files="$(find "$dir" -maxdepth 1 -type f -name '[0-9][0-9][0-9][0-9]_*.sql' 2>/dev/null | sort || true)"
  if [ -z "$files" ]; then
    echo "[migrate] no [0-9][0-9][0-9][0-9]_*.sql files in $dir" >&2
    return 1
  fi
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local base n
    base="$(basename "$f")"
    if [[ ! "$base" =~ ^([0-9]{4})_([a-z0-9_]+)\.sql$ ]]; then
      echo "[migrate] invalid migration filename: $base (expected <4-digit>_<lower_slug>.sql)" >&2
      bad=1
      continue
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
      printf '%d\t%s\n' "$(vnum "$(basename "$f")")" "$f"
    done | sort -t "$(printf '\t')" -k1,1n -k2,2
  )"
  dup="$(printf '%s\n' "$sorted" | cut -f1 | uniq -d | head -5)"
  if [ -n "$dup" ]; then
    echo "[migrate] duplicate migration version number(s) in $dir:" >&2
    printf '%s\n' "$sorted" | awk -F '\t' '{print $1" "$2}' >&2
    return 1
  fi

  local expected=1
  while IFS=$'\t' read -r num f; do
    [ -n "$f" ] || continue
    local actual="$((10#$num))"
    if [ "$actual" -ne "$expected" ]; then
      printf '[migrate] non-contiguous migration version in %s: expected %04d, got %s\n' \
        "$dir" "$expected" "$(basename "$f")" >&2
      return 1
    fi
    expected=$((expected + 1))
  done <<EOF
$sorted
EOF

  printf '%s\n' "$sorted" | cut -f2-
}

# O(M) 单次 awk 扫描完成漂移/校验和预检与执行计划生成（兼容 POSIX / macOS Bash 3.2）
build_migration_plan() {
  local applied_file="$1" files_file="$2" local_file="$3"
  local drift_file="$4" mismatch_file="$5" plan_file="$6"
  : > "$local_file"
  : > "$drift_file"
  : > "$mismatch_file"
  : > "$plan_file"

  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local name sum
    name="$(basename "$f")"
    sum="$(sha256_file "$f")"
    printf '%s\t%s\t%s\n' "$name" "$sum" "$f" >> "$local_file"
  done < "$files_file"

  awk -F '\t' \
    -v drift_out="$drift_file" \
    -v mismatch_out="$mismatch_file" \
    -v plan_out="$plan_file" '
    FILENAME == ARGV[1] {
      if ($1 != "") {
        if (!($1 in applied)) {
          applied_order[++n_applied] = $1
        }
        applied[$1] = $2
      }
      next
    }
    {
      name = $1; sum = $2; path = $3
      seen[name] = 1
      if (name in applied) {
        if (applied[name] != sum) {
          printf "%s recorded=%s actual=%s\n", name, substr(applied[name], 1, 12), substr(sum, 1, 12) >> mismatch_out
        }
        printf "APPLIED\t%s\t%s\t%s\n", name, sum, path >> plan_out
      } else {
        printf "PENDING\t%s\t%s\t%s\n", name, sum, path >> plan_out
      }
    }
    END {
      for (i = 1; i <= n_applied; i++) {
        ver = applied_order[i]
        if (!(ver in seen)) {
          print ver >> drift_out
        }
      }
    }
  ' "$applied_file" "$local_file"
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

#!/usr/bin/env bash
# 数据库版本化迁移治理（docs/12 §1.1 #17 / ADR-043 PostgreSQL 18 + ClickHouse）：
# - 顺序应用 migrations/postgres/V*.sql 与 migrations/clickhouse/V*.sql，并登记版本表；
# - 每次执行计算并校验文件 SHA-256 checksum，发现已应用迁移被篡改时 fail-fast 阻断；
# - 支持 --status（查看状态）、--verify（校验完整性）、--dry-run（预览）、--base N（基线登记）。
#
# 用法：
#   PGPASSWORD=... scripts/migrate/apply.sh [--target pg|ck|all] [--status|--verify|--dry-run] [--base N]
#
# 环境变量（凭据零默认密码字面量）：
#   PG: PGHOST/HQ_PG_HOST(127.0.0.1) PGPORT/HQ_PG_PORT(23001) PGUSER/HQ_PG_USER(hqpush)
#       PGPASSWORD/HQ_PG_PASSWORD(必填) PGDATABASE/HQ_PG_DB(hqpush) PSQL_BIN(psql)
#   CK: CH_URL(http://127.0.0.1:23004) CH_USER(hqpush) CH_PASSWORD(dev可空)
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
TARGET="pg"
MODE="apply" # apply | status | verify | dry-run
BASE=0

usage() {
  cat <<'EOF'
Usage: scripts/migrate/apply.sh [options]
  --target pg|ck|all   Target database (default: pg)
  --status             Print applied/pending/checksum status without mutating
  --verify             Verify SHA-256 checksums of all applied migrations
  --dry-run            Preview pending migrations without executing
  --base N             Record V1..VN as baseline without executing
  -h, --help           Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --target)  TARGET="${2:-pg}"; shift 2 ;;
    --status)  MODE="status"; shift ;;
    --verify)  MODE="verify"; shift ;;
    --dry-run) MODE="dry-run"; shift ;;
    --base)    BASE="${2:-0}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

case "$TARGET" in
  pg|ck|all) ;;
  *) echo "invalid --target: $TARGET (expected pg|ck|all)" >&2; exit 2 ;;
esac

# 跨平台 SHA-256（macOS shasum / Linux sha256sum）
sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

# vnum 从 V{n}__slug.sql 提取版本号；非标准命名返回 -1
vnum() {
  local n
  n="$(echo "$1" | sed -E 's/^V([0-9]+)__.*/\1/')"
  case "$n" in ''|*[!0-9]*) echo -1 ;; *) echo "$n" ;; esac
}

list_sql_files() {
  local dir="$1"
  find "$dir" -maxdepth 1 -type f -name 'V*.sql' 2>/dev/null \
    | while IFS= read -r f; do
        local name n
        name="$(basename "$f")"
        n="$(vnum "$name")"
        printf '%010d\t%s\n' "$(( n < 0 ? 999999999 : n ))" "$f"
      done \
    | sort -k1,1n -k2,2 \
    | cut -f2-
}

# ==================== PostgreSQL 18 ====================
run_pg() {
  local dir="$ROOT_DIR/migrations/postgres"
  PGHOST="${PGHOST:-${HQ_PG_HOST:-127.0.0.1}}"
  PGPORT="${PGPORT:-${HQ_PG_PORT:-23001}}"
  PGUSER="${PGUSER:-${HQ_PG_USER:-hqpush}}"
  PGPASSWORD="${PGPASSWORD:-${HQ_PG_PASSWORD:-}}"
  : "${PGPASSWORD:?PGPASSWORD (or HQ_PG_PASSWORD) required}"
  PGDATABASE="${PGDATABASE:-${HQ_PG_DB:-hqpush}}"
  PSQL_BIN="${PSQL_BIN:-psql}"
  export PGHOST PGPORT PGUSER PGPASSWORD PGDATABASE

  case "$PSQL_BIN" in
    docker\ exec*) PSQL_BIN="${PSQL_BIN/docker exec/docker exec -i}" ;;
  esac

  p() { $PSQL_BIN -v ON_ERROR_STOP=1 -Atq "$@"; }

  p -c "CREATE TABLE IF NOT EXISTS schema_migrations (
    version    VARCHAR(64) PRIMARY KEY,
    checksum   VARCHAR(64),
    applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
  )"
  p -c "ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS checksum VARCHAR(64)"

  local applied=0 skipped=0 pending=0 mismatch=0
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local name sum existing rec_sum n
    name="$(basename "$f")"
    sum="$(sha256_file "$f")"
    existing="$(p -c "SELECT COALESCE(checksum, '') FROM schema_migrations WHERE version='${name}' LIMIT 1")"

    if [ -n "$(p -c "SELECT 1 FROM schema_migrations WHERE version='${name}' LIMIT 1")" ]; then
      if [ -n "$existing" ] && [ "$existing" != "$sum" ]; then
        echo "[pg] CHECKSUM MISMATCH: $name (recorded=${existing:0:12} actual=${sum:0:12})" >&2
        mismatch=$((mismatch + 1))
        continue
      fi
      if [ "$MODE" = "status" ]; then
        printf '[pg] APPLIED  %-40s sha256=%s\n' "$name" "${sum:0:12}"
      fi
      skipped=$((skipped + 1))
      continue
    fi

    if [ "$MODE" = "status" ]; then
      printf '[pg] PENDING  %-40s sha256=%s\n' "$name" "${sum:0:12}"
      pending=$((pending + 1))
      continue
    fi
    if [ "$MODE" = "verify" ]; then
      pending=$((pending + 1))
      continue
    fi

    n="$(vnum "$name")"
    if [ "$BASE" -gt 0 ] && [ "$n" -ge 0 ] && [ "$n" -le "$BASE" ]; then
      if [ "$MODE" = "dry-run" ]; then
        echo "[pg] dry-run baseline(<=V$BASE): $name"
      else
        p -c "INSERT INTO schema_migrations(version, checksum) VALUES('${name}', '${sum}') ON CONFLICT (version) DO NOTHING"
        echo "[pg] baseline(<=V$BASE) $name"
      fi
      skipped=$((skipped + 1))
      continue
    fi

    if [ "$MODE" = "dry-run" ]; then
      echo "[pg] dry-run apply: $name (sha256=${sum:0:12})"
      pending=$((pending + 1))
      continue
    fi

    echo "[pg] applying $name (sha256=${sum:0:12})"
    p < "$f"
    p -c "INSERT INTO schema_migrations(version, checksum) VALUES('${name}', '${sum}') ON CONFLICT (version) DO NOTHING"
    applied=$((applied + 1))
  done < <(list_sql_files "$dir")

  if [ "$mismatch" -gt 0 ]; then
    echo "[pg] FAILED: $mismatch applied migration(s) modified after execution" >&2
    return 1
  fi
  echo "[pg] $MODE done: applied=$applied skipped=$skipped pending=$pending"
}

# ==================== ClickHouse ====================
run_ck() {
  local dir="$ROOT_DIR/migrations/clickhouse"
  local ch_url="${CH_URL:-${HQ_CLICKHOUSE_URL:-http://127.0.0.1:23004}}"
  local ch_user="${CH_USER:-${HQ_CLICKHOUSE_USER:-hqpush}}"
  local ch_pass="${CH_PASSWORD:-${HQ_CLICKHOUSE_PASSWORD:-}}"

  ck_exec() {
    local sql="$1"
    if [ -n "$ch_pass" ]; then
      curl -fsS -u "${ch_user}:${ch_pass}" "${ch_url}/" --data-binary "$sql"
    else
      curl -fsS "${ch_url}/" --data-binary "$sql"
    fi
  }

  ck_exec "CREATE TABLE IF NOT EXISTS schema_migrations_ck (
    version    String,
    checksum   String,
    applied_at DateTime DEFAULT now()
  ) ENGINE = MergeTree ORDER BY version" >/dev/null

  local applied=0 skipped=0 pending=0 mismatch=0
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local name sum existing n
    name="$(basename "$f")"
    sum="$(sha256_file "$f")"
    existing="$(ck_exec "SELECT checksum FROM schema_migrations_ck WHERE version='${name}' LIMIT 1 FORMAT TSVRaw" || true)"

    if [ -n "$existing" ]; then
      if [ "$existing" != "$sum" ]; then
        echo "[ck] CHECKSUM MISMATCH: $name (recorded=${existing:0:12} actual=${sum:0:12})" >&2
        mismatch=$((mismatch + 1))
        continue
      fi
      if [ "$MODE" = "status" ]; then
        printf '[ck] APPLIED  %-40s sha256=%s\n' "$name" "${sum:0:12}"
      fi
      skipped=$((skipped + 1))
      continue
    fi

    if [ "$MODE" = "status" ]; then
      printf '[ck] PENDING  %-40s sha256=%s\n' "$name" "${sum:0:12}"
      pending=$((pending + 1))
      continue
    fi
    if [ "$MODE" = "verify" ]; then
      pending=$((pending + 1))
      continue
    fi

    n="$(vnum "$name")"
    if [ "$BASE" -gt 0 ] && [ "$n" -ge 0 ] && [ "$n" -le "$BASE" ]; then
      if [ "$MODE" = "dry-run" ]; then
        echo "[ck] dry-run baseline(<=V$BASE): $name"
      else
        ck_exec "INSERT INTO schema_migrations_ck (version, checksum) VALUES ('${name}', '${sum}')" >/dev/null
        echo "[ck] baseline(<=V$BASE) $name"
      fi
      skipped=$((skipped + 1))
      continue
    fi

    if [ "$MODE" = "dry-run" ]; then
      echo "[ck] dry-run apply: $name (sha256=${sum:0:12})"
      pending=$((pending + 1))
      continue
    fi

    echo "[ck] applying $name (sha256=${sum:0:12})"
    python3 - "$f" "$ch_url" "$ch_user" "$ch_pass" <<'PY'
import pathlib, re, sys, urllib.request, base64

sql_path, url, user, pwd = sys.argv[1:5]
raw = pathlib.Path(sql_path).read_text(encoding="utf-8")
# 去除单行注释后按分号拆分多条 DDL（ClickHouse HTTP 接口单请求单语句）
cleaned = "\n".join(re.sub(r"--[^\n]*", "", line) for line in raw.splitlines())
stmts = [s.strip() for s in cleaned.split(";") if s.strip()]
headers = {"Content-Type": "text/plain; charset=utf-8"}
if pwd:
    token = base64.b64encode(f"{user}:{pwd}".encode("utf-8")).decode("ascii")
    headers["Authorization"] = f"Basic {token}"
for stmt in stmts:
    req = urllib.request.Request(f"{url.rstrip('/')}/", data=stmt.encode("utf-8"), headers=headers, method="POST")
    with urllib.request.urlopen(req, timeout=30) as resp:
        resp.read()
PY
    ck_exec "INSERT INTO schema_migrations_ck (version, checksum) VALUES ('${name}', '${sum}')" >/dev/null
    applied=$((applied + 1))
  done < <(list_sql_files "$dir")

  if [ "$mismatch" -gt 0 ]; then
    echo "[ck] FAILED: $mismatch applied migration(s) modified after execution" >&2
    return 1
  fi
  echo "[ck] $MODE done: applied=$applied skipped=$skipped pending=$pending"
}

if [ "$TARGET" = "pg" ] || [ "$TARGET" = "all" ]; then
  run_pg
fi
if [ "$TARGET" = "ck" ] || [ "$TARGET" = "all" ]; then
  run_ck
fi

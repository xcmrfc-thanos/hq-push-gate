#!/usr/bin/env bash
# 数据库版本化迁移治理（docs/12 §1.1 #17 / ADR-043 PostgreSQL 18 + ClickHouse）：
# - 按版本号数值排序应用 migrations/postgres/V*.sql 与 migrations/clickhouse/V*.sql（V1 < V2 < V10）；
# - 每个 PG 迁移在单事务中执行并登记 schema_migrations（迁移失败 DDL 与登记一起回滚）；
# - 事务内持 pg_advisory_xact_lock 串行化并发迁移执行器（K8s Job 并发/多实例同时跑不会重复执行）；
# - 执行前计算并校验文件 SHA-256 checksum：已应用迁移被篡改、或 DB 记录在仓库缺失（drift）时 fail-fast；
# - 支持 --status（查看状态）、--verify（校验完整性）、--dry-run（预览）、--base N（基线登记）、
#   --no-transaction（仅用于 CONCURRENTLY 等不能进事务的在线 DDL；失败可能部分生效，见 docs/ops/migrations.md）。
#
# 用法：
#   PGPASSWORD=... scripts/migrate/apply.sh [--target pg|ck|all] [--status|--verify|--dry-run] [--base N] [--no-transaction]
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
    --target)  TARGET="${2:-pg}"; shift 2 ;;
    --status)  MODE="status"; shift ;;
    --verify)  MODE="verify"; shift ;;
    --dry-run) MODE="dry-run"; shift ;;
    --base)    BASE="${2:-0}"; shift 2 ;;
    --no-transaction) NO_TRANSACTION=1; shift ;;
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

# 收集并校验迁移文件：严格命名 V{n}__{slug}.sql；按数值版本号升序（V1<V2<V10）；
# 重复版本号/非法文件名直接报错（返回 1），不支持的文件以 stderr 输出原因。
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
  if [ "$bad" -ne 0 ]; then
    return 1
  fi
  # 数值排序输出：zero-pad 版本号为主键，路径为次键
  local sorted
  sorted="$(
    printf '%s\n' "$files" | while IFS= read -r f; do
      [ -n "$f" ] || continue
      local base n
      base="$(basename "$f")"
      n="$(vnum "$base")"
      printf '%010d\t%s\n' "$n" "$f"
    done | sort -t "$(printf '\t')" -k1,1n -k2,2
  )"
  local dup
  dup="$(printf '%s\n' "$sorted" | cut -f1 | uniq -d | head -5)"
  if [ -n "$dup" ]; then
    echo "[migrate] duplicate migration version number(s) in $dir:" >&2
    printf '%s\n' "$sorted" | awk -F '\t' '{print $1" "$2}' >&2
    return 1
  fi
  printf '%s\n' "$sorted" | cut -f2-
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

  # 注意 </dev/null：避免 while read < files.txt 循环里 psql（或 docker exec -i）吞掉后续行
  p() { $PSQL_BIN -v ON_ERROR_STOP=1 -Atq "$@" </dev/null; }

  local tmpdir
  tmpdir="$(mktemp -d)"
  # shellcheck disable=SC2064
  trap "rm -rf '$tmpdir'" RETURN

  local files_file="$tmpdir/files.txt"
  if ! list_sql_files "$dir" > "$files_file"; then
    return 1
  fi
  [ -s "$files_file" ] || { echo "[pg] no migration files found in $dir" >&2; return 1; }

  # schema_migrations 元数据表：对旧表补齐 checksum 列（幂等）
  p -c "SELECT pg_advisory_xact_lock(${PG_LOCK_KEY}); CREATE TABLE IF NOT EXISTS schema_migrations (
    version    VARCHAR(64) PRIMARY KEY,
    checksum   VARCHAR(64),
    applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
  ); ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS checksum VARCHAR(64);" >/dev/null

  # ---- 预检：已应用记录漂移（DB 有但仓库无文件）/ checksum 不一致 / 旧记录 checksum 为空 ----
  local applied_file="$tmpdir/applied.txt"
  p -c "SELECT version FROM schema_migrations ORDER BY version" > "$applied_file"
  local drift_file="$tmpdir/drift.txt"
  : > "$drift_file"
  while IFS= read -r ver; do
    [ -n "$ver" ] || continue
    if ! grep -Fxq "$dir/$ver" "$files_file"; then
      echo "$ver" >> "$drift_file"
    fi
  done < "$applied_file"

  local mismatch_file="$tmpdir/mismatch.txt"
  local legacy_file="$tmpdir/legacy.txt"
  : > "$mismatch_file"
  : > "$legacy_file"
  local applied=0 skipped=0 pending=0

  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local name sum existing
    name="$(basename "$f")"
    sum="$(sha256_file "$f")"
    existing="$(p -c "SELECT COALESCE(checksum, '') FROM schema_migrations WHERE version='${name}' LIMIT 1")"
    if [ -n "$(p -c "SELECT 1 FROM schema_migrations WHERE version='${name}' LIMIT 1")" ]; then
      if [ -z "$existing" ]; then
        echo "$name|$sum" >> "$legacy_file"
      elif [ "$existing" != "$sum" ]; then
        echo "$name recorded=${existing:0:12} actual=${sum:0:12}" >> "$mismatch_file"
      fi
    fi
  done < "$files_file"

  local drift_count mismatch_count
  drift_count="$(wc -l < "$drift_file" | tr -d ' ')"
  mismatch_count="$(wc -l < "$mismatch_file" | tr -d ' ')"

  # 预检失败：apply 模式在改动任何数据前 fail-fast；status/verify/dry-run 打印状态后返回非 0
  if [ "$drift_count" -gt 0 ] || [ "$mismatch_count" -gt 0 ]; then
    while IFS= read -r ver; do
      [ -n "$ver" ] || continue
      echo "[pg] DRIFT: schema_migrations 记录 '$ver' 在仓库 migrations/postgres 中缺失" >&2
    done < "$drift_file"
    while IFS= read -r line; do
      [ -n "$line" ] || continue
      echo "[pg] CHECKSUM MISMATCH: $line" >&2
    done < "$mismatch_file"
    if [ "$MODE" = "apply" ]; then
      echo "[pg] FAILED: preflight found drift=$drift_count mismatch=$mismatch_count; aborting before applying any migration" >&2
      return 1
    fi
  fi

  # apply 模式：对旧记录 checksum 为空的行回填（不改变已应用事实），保证后续一致性校验可用
  if [ "$MODE" = "apply" ] || [ "$MODE" = "dry-run" ]; then
    while IFS='|' read -r lname lsum; do
      [ -n "${lname:-}" ] || continue
      if [ "$MODE" = "apply" ]; then
        p -c "UPDATE schema_migrations SET checksum='${lsum}' WHERE version='${lname}' AND (checksum IS NULL OR checksum='')" >/dev/null
        echo "[pg] backfilled checksum for legacy record $lname"
      else
        echo "[pg] dry-run would backfill checksum for legacy record $lname"
      fi
    done < "$legacy_file"
  fi

  # 应用阶段
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local name sum existing n
    name="$(basename "$f")"
    sum="$(sha256_file "$f")"
    existing="$(p -c "SELECT COALESCE(checksum, '') FROM schema_migrations WHERE version='${name}' LIMIT 1")"

    if [ -n "$(p -c "SELECT 1 FROM schema_migrations WHERE version='${name}' LIMIT 1")" ]; then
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
        p -c "SELECT pg_advisory_xact_lock(${PG_LOCK_KEY}); INSERT INTO schema_migrations(version, checksum) VALUES('${name}', '${sum}') ON CONFLICT (version) DO NOTHING" >/dev/null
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

    echo "[pg] applying $name (sha256=${sum:0:12})${NO_TRANSACTION:+$([ "$NO_TRANSACTION" = "1" ] && echo ' [no-transaction]' || true)}"
    local escaped_path
    escaped_path="$(printf '%s' "$f" | sed "s/'/'\\\\''/g")"
    local run_in_tx=1
    [ "$NO_TRANSACTION" = "1" ] && run_in_tx=0
    if [ "$run_in_tx" = "1" ]; then
      # --single-transaction：迁移 SQL 与 schema_migrations 登记同事务；任一步失败整体回滚。
      # 事务内 advisory lock + 事务内重查 applied，保证多个执行器并发时只有一个真正应用。
      $PSQL_BIN -v ON_ERROR_STOP=1 --single-transaction -v ver="$name" -v sum="$sum" >/dev/null <<SQL
SELECT pg_advisory_xact_lock(${PG_LOCK_KEY});
SELECT COUNT(*) AS already_applied FROM schema_migrations WHERE version = :'ver';
\gset
\if :already_applied
  \echo '[pg] skip (already applied by concurrent runner): ' :ver
\else
  \i '$escaped_path'
  INSERT INTO schema_migrations(version, checksum) VALUES (:'ver', :'sum');
\endif
SQL
    else
      # --no-transaction：适用于 CREATE INDEX CONCURRENTLY 等不能进事务的在线 DDL；
      # advisory lock 在会话级持有直到语句结束，失败可能部分生效（需人工核对并修复，见文档）。
      $PSQL_BIN -v ON_ERROR_STOP=1 -v ver="$name" -v sum="$sum" >/dev/null <<SQL
SELECT pg_advisory_lock(${PG_LOCK_KEY});
SELECT COUNT(*) AS already_applied FROM schema_migrations WHERE version = :'ver';
\gset
\if :already_applied
  \echo '[pg] skip (already applied by concurrent runner): ' :ver
\else
  \i '$escaped_path'
  INSERT INTO schema_migrations(version, checksum) VALUES (:'ver', :'sum');
\endif
SELECT pg_advisory_unlock(${PG_LOCK_KEY});
SQL
    fi
    # 并发执行器可能已抢先应用：以事务内重查为准，若此时已存在记录则不计入 applied
    if [ -n "$(p -c "SELECT 1 FROM schema_migrations WHERE version='${name}' LIMIT 1")" ]; then
      applied=$((applied + 1))
    fi
  done < "$files_file"

  if [ "$drift_count" -gt 0 ] || [ "$mismatch_count" -gt 0 ]; then
    echo "[pg] FAILED: drift=$drift_count mismatch=$mismatch_count applied migration(s) inconsistent" >&2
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
      curl -fsS -m 30 -u "${ch_user}:${ch_pass}" "${ch_url}/" --data-binary "$sql"
    else
      curl -fsS -m 30 "${ch_url}/" --data-binary "$sql"
    fi
  }

  local tmpdir
  tmpdir="$(mktemp -d)"
  # shellcheck disable=SC2064
  trap "rm -rf '$tmpdir'" RETURN
  local files_file="$tmpdir/files.txt"
  if ! list_sql_files "$dir" > "$files_file"; then
    return 1
  fi

  ck_exec "CREATE TABLE IF NOT EXISTS schema_migrations_ck (
    version    String,
    checksum   String,
    applied_at DateTime DEFAULT now()
  ) ENGINE = MergeTree ORDER BY version" >/dev/null

  local applied_file="$tmpdir/applied.txt"
  ck_exec "SELECT version FROM schema_migrations_ck ORDER BY version FORMAT TSVRaw" > "$applied_file" 2>/dev/null || : > "$applied_file"
  local drift_file="$tmpdir/drift.txt"
  : > "$drift_file"
  while IFS= read -r ver; do
    [ -n "$ver" ] || continue
    if ! grep -Fxq "$dir/$ver" "$files_file"; then
      echo "$ver" >> "$drift_file"
    fi
  done < "$applied_file"

  local mismatch_file="$tmpdir/mismatch.txt"
  : > "$mismatch_file"
  local applied=0 skipped=0 pending=0

  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local name sum existing
    name="$(basename "$f")"
    sum="$(sha256_file "$f")"
    existing="$(ck_exec "SELECT checksum FROM schema_migrations_ck WHERE version='${name}' LIMIT 1 FORMAT TSVRaw" 2>/dev/null | tr -d '\r\n' || true)"
    if [ -n "$existing" ] && [ "$existing" != "$sum" ]; then
      echo "$name recorded=${existing:0:12} actual=${sum:0:12}" >> "$mismatch_file"
    fi
  done < "$files_file"

  local drift_count mismatch_count
  drift_count="$(wc -l < "$drift_file" | tr -d ' ')"
  mismatch_count="$(wc -l < "$mismatch_file" | tr -d ' ')"
  if [ "$drift_count" -gt 0 ] || [ "$mismatch_count" -gt 0 ]; then
    while IFS= read -r ver; do
      [ -n "$ver" ] || continue
      echo "[ck] DRIFT: schema_migrations_ck 记录 '$ver' 在仓库 migrations/clickhouse 中缺失" >&2
    done < "$drift_file"
    while IFS= read -r line; do
      [ -n "$line" ] || continue
      echo "[ck] CHECKSUM MISMATCH: $line" >&2
    done < "$mismatch_file"
    if [ "$MODE" = "apply" ]; then
      echo "[ck] FAILED: preflight found drift=$drift_count mismatch=$mismatch_count; aborting before applying any migration" >&2
      return 1
    fi
  fi

  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local name sum existing n
    name="$(basename "$f")"
    sum="$(sha256_file "$f")"
    existing="$(ck_exec "SELECT checksum FROM schema_migrations_ck WHERE version='${name}' LIMIT 1 FORMAT TSVRaw" 2>/dev/null | tr -d '\r\n' || true)"

    if [ -n "$existing" ]; then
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
    # ClickHouse 无多语句事务：每条 DDL 需自身幂等（IF NOT EXISTS 等）；成功后才登记 checksum
    local existing_now
    existing_now="$(ck_exec "SELECT checksum FROM schema_migrations_ck WHERE version='${name}' LIMIT 1 FORMAT TSVRaw" 2>/dev/null | tr -d '\r\n' || true)"
    if [ -z "$existing_now" ]; then
      ck_exec "INSERT INTO schema_migrations_ck (version, checksum) VALUES ('${name}', '${sum}')" >/dev/null
    fi
    applied=$((applied + 1))
  done < "$files_file"

  if [ "$drift_count" -gt 0 ] || [ "$mismatch_count" -gt 0 ]; then
    echo "[ck] FAILED: drift=$drift_count mismatch=$mismatch_count applied migration(s) inconsistent" >&2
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

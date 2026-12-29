#!/usr/bin/env bash
# PostgreSQL 18 迁移执行器（由 scripts/migrate/apply.sh source 加载）：
# - 使用 advisory lock 串行化并发执行器；
# - 迁移 SQL 通过 stdin 传入 psql（兼容宿主机 psql 与 docker exec 容器内执行，避免宿主机路径 \i 失败）；
# - 通过标记输出精确区分本实例应用与并发跳过，避免 applied 计数反转。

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

  # docker exec 未带 -i 时补充 -i 以保证 stdin 透传到容器内 psql
  case "$PSQL_BIN" in
    "docker exec -i"*|"docker exec -ti"*|"docker exec -it"*) ;;
    "docker exec"*) PSQL_BIN="${PSQL_BIN/docker exec/docker exec -i}" ;;
  esac

  # </dev/null 防止循环内 psql 消费文件列表 stdin
  p() { $PSQL_BIN -v ON_ERROR_STOP=1 -Atq "$@" </dev/null; }

  local tmpdir
  tmpdir="$(mktemp -d)"
  # shellcheck disable=SC2064
  trap "rm -rf '$tmpdir'" RETURN

  local files_file="$tmpdir/files.txt"
  list_sql_files "$dir" > "$files_file" || return 1
  [ -s "$files_file" ] || { echo "[pg] no migration files found in $dir" >&2; return 1; }

  p -c "SELECT pg_advisory_xact_lock(${PG_LOCK_KEY});
    CREATE TABLE IF NOT EXISTS schema_migrations (
      version    VARCHAR(64) PRIMARY KEY,
      checksum   VARCHAR(64) NOT NULL,
      applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
    );" >/dev/null

  # 读取全部已应用记录用于漂移与 checksum 校验
  local applied_file="$tmpdir/applied.tsv"
  p -c "SELECT version || E'\t' || checksum FROM schema_migrations ORDER BY version" > "$applied_file"

  local drift_file="$tmpdir/drift.txt"
  local mismatch_file="$tmpdir/mismatch.txt"
  : > "$drift_file"
  : > "$mismatch_file"

  while IFS=$'\t' read -r ver _; do
    [ -n "$ver" ] || continue
    if ! grep -Fxq "$dir/$ver" "$files_file"; then
      echo "$ver" >> "$drift_file"
    fi
  done < "$applied_file"

  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local name sum existing
    name="$(basename "$f")"
    sum="$(sha256_file "$f")"
    existing="$(awk -F '\t' -v v="$name" '$1==v {print $2; exit}' "$applied_file")"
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
      echo "[pg] DRIFT: schema_migrations record '$ver' missing in migrations/postgres" >&2
    done < "$drift_file"
    while IFS= read -r line; do
      [ -n "$line" ] || continue
      echo "[pg] CHECKSUM MISMATCH: $line" >&2
    done < "$mismatch_file"
    if [ "$MODE" = "apply" ]; then
      echo "[pg] FAILED: preflight found drift=$drift_count mismatch=$mismatch_count; aborting" >&2
      return 1
    fi
  fi

  local applied=0 skipped=0 pending=0
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    local name sum existing n
    name="$(basename "$f")"
    sum="$(sha256_file "$f")"
    existing="$(awk -F '\t' -v v="$name" '$1==v {print $2; exit}' "$applied_file")"

    if [ -n "$existing" ]; then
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
    if [ "$BASE" -gt 0 ] && [ "$n" -ge 1 ] && [ "$n" -le "$BASE" ]; then
      if [ "$MODE" = "dry-run" ]; then
        echo "[pg] dry-run baseline(<=V$BASE): $name"
      else
        p -c "SELECT pg_advisory_xact_lock(${PG_LOCK_KEY});
          INSERT INTO schema_migrations(version, checksum) VALUES('${name}', '${sum}')
          ON CONFLICT (version) DO NOTHING;" >/dev/null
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

    local suffix=""
    [ "$NO_TRANSACTION" = "1" ] && suffix=" [no-transaction]"
    echo "[pg] applying $name (sha256=${sum:0:12})${suffix}"

    local out=""
    local stream_file="$tmpdir/run.sql"
    {
      if [ "$NO_TRANSACTION" = "1" ]; then
        printf 'SELECT pg_advisory_lock(%s);\n' "$PG_LOCK_KEY"
      else
        printf 'SELECT pg_advisory_xact_lock(%s);\n' "$PG_LOCK_KEY"
      fi
      cat <<'SQL'
SELECT COUNT(*) AS already_applied FROM schema_migrations WHERE version = :'ver';
\gset
\if :already_applied
\echo __MIGRATE_SKIPPED__
\else
SQL
      cat "$f"
      printf '\n'
      cat <<'SQL'
INSERT INTO schema_migrations(version, checksum) VALUES (:'ver', :'sum');
\echo __MIGRATE_APPLIED__
\endif
SQL
      if [ "$NO_TRANSACTION" = "1" ]; then
        printf 'SELECT pg_advisory_unlock(%s);\n' "$PG_LOCK_KEY"
      fi
    } > "$stream_file"

    if [ "$NO_TRANSACTION" = "1" ]; then
      out="$($PSQL_BIN -v ON_ERROR_STOP=1 -Atq -v ver="$name" -v sum="$sum" < "$stream_file")"
    else
      out="$($PSQL_BIN -v ON_ERROR_STOP=1 -Atq --single-transaction -v ver="$name" -v sum="$sum" < "$stream_file")"
    fi

    if printf '%s\n' "$out" | grep -Fxq "__MIGRATE_APPLIED__"; then
      applied=$((applied + 1))
    elif printf '%s\n' "$out" | grep -Fxq "__MIGRATE_SKIPPED__"; then
      echo "[pg] skip (already applied by concurrent runner): $name"
      skipped=$((skipped + 1))
    else
      echo "[pg] FAILED: unexpected psql output while applying $name" >&2
      return 1
    fi
  done < "$files_file"

  if [ "$drift_count" -gt 0 ] || [ "$mismatch_count" -gt 0 ]; then
    echo "[pg] FAILED: drift=$drift_count mismatch=$mismatch_count applied migration(s) inconsistent" >&2
    return 1
  fi
  echo "[pg] $MODE done: applied=$applied skipped=$skipped pending=$pending"
}

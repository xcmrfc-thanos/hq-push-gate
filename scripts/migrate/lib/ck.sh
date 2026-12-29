#!/usr/bin/env bash
# ClickHouse 迁移执行器（由 scripts/migrate/apply.sh source 加载）：
# - 全部 HTTP 请求经 scripts/migrate/lib/ck_exec.py 发出，凭据通过 HQ_CH_USER/HQ_CH_PASS 环境变量传递，
#   严禁将密码拼入 CLI 参数，并在用户名非空时始终发送 Basic Auth（即使密码为空）；
# - 元数据表采用 ReplacingMergeTree(applied_at) 并配合 FINAL 读取，保证并发插入幂等去重。

run_ck() {
  local dir="$ROOT_DIR/migrations/clickhouse"
  local ch_url="${CH_URL:-${HQ_CLICKHOUSE_URL:-http://127.0.0.1:23004}}"
  local ch_user="${CH_USER:-${HQ_CLICKHOUSE_USER:-hqpush}}"
  local ch_pass="${CH_PASSWORD:-${HQ_CLICKHOUSE_PASSWORD:-}}"
  local ck_py="$SCRIPT_DIR/lib/ck_exec.py"

  export HQ_CH_USER="$ch_user"
  export HQ_CH_PASS="$ch_pass"

  ck_query() { python3 "$ck_py" --url "$ch_url" --sql "$1"; }
  ck_apply_file() { python3 "$ck_py" --url "$ch_url" --file "$1"; }

  local tmpdir
  tmpdir="$(mktemp -d)"
  # shellcheck disable=SC2064
  trap "rm -rf '$tmpdir'" RETURN

  local files_file="$tmpdir/files.txt"
  list_sql_files "$dir" > "$files_file" || return 1

  ck_query "CREATE TABLE IF NOT EXISTS schema_migrations_ck (
    version    String,
    checksum   String,
    applied_at DateTime64(3) DEFAULT now64(3)
  ) ENGINE = ReplacingMergeTree(applied_at)
  ORDER BY version" >/dev/null

  local applied_file="$tmpdir/applied.tsv"
  ck_query "SELECT version, checksum FROM schema_migrations_ck FINAL ORDER BY version FORMAT TSVRaw" > "$applied_file"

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
      echo "[ck] DRIFT: schema_migrations_ck record '$ver' missing in migrations/clickhouse" >&2
    done < "$drift_file"
    while IFS= read -r line; do
      [ -n "$line" ] || continue
      echo "[ck] CHECKSUM MISMATCH: $line" >&2
    done < "$mismatch_file"
    if [ "$MODE" = "apply" ]; then
      echo "[ck] FAILED: preflight found drift=$drift_count mismatch=$mismatch_count; aborting" >&2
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
    if [ "$BASE" -gt 0 ] && [ "$n" -ge 1 ] && [ "$n" -le "$BASE" ]; then
      if [ "$MODE" = "dry-run" ]; then
        echo "[ck] dry-run baseline(<=V$BASE): $name"
      else
        ck_query "INSERT INTO schema_migrations_ck (version, checksum) VALUES ('${name}', '${sum}')" >/dev/null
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
    ck_apply_file "$f"

    # ClickHouse 无多语句事务：DDL 均需幂等（IF NOT EXISTS），全部成功后登记版本；
    # 配合 ReplacingMergeTree + FINAL 去重，并按重查结果区分并发跳过。
    local existing_now
    existing_now="$(ck_query "SELECT checksum FROM schema_migrations_ck FINAL WHERE version='${name}' LIMIT 1 FORMAT TSVRaw" | tr -d '\r\n')"
    if [ -z "$existing_now" ]; then
      ck_query "INSERT INTO schema_migrations_ck (version, checksum) VALUES ('${name}', '${sum}')" >/dev/null
      applied=$((applied + 1))
    else
      echo "[ck] skip (already applied by concurrent runner): $name"
      skipped=$((skipped + 1))
    fi
  done < "$files_file"

  if [ "$drift_count" -gt 0 ] || [ "$mismatch_count" -gt 0 ]; then
    echo "[ck] FAILED: drift=$drift_count mismatch=$mismatch_count applied migration(s) inconsistent" >&2
    return 1
  fi
  echo "[ck] $MODE done: applied=$applied skipped=$skipped pending=$pending"
}

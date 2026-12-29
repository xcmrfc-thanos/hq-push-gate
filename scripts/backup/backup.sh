#!/usr/bin/env bash
# Automated backup for PostgreSQL 18 and ClickHouse (logical/basebackup + FREEZE + optional S3 upload).
#
# Credentials are read solely from environment variables.
# Restore procedures: scripts/restore/restore.sh and docs/ops/runbooks/backup-restore.md.
set -euo pipefail

MODE="${BACKUP_MODE:-${MODE:-full}}"
SKIP_PG="${SKIP_PG:-0}"
SKIP_CK="${SKIP_CK:-0}"
NO_UPLOAD="${NO_UPLOAD:-0}"
DRY_RUN="${DRY_RUN:-0}"

usage() {
  cat <<'EOF'
Usage: scripts/backup/backup.sh [options]
  --mode full|basebackup   PostgreSQL backup mode (default: full)
  --skip-pg                Skip PostgreSQL backup
  --skip-ck                Skip ClickHouse FREEZE
  --no-upload              Skip S3 upload even if S3_BUCKET is set
  --dry-run                Print resolved plan without touching DB/S3
  -h, --help               Show this help

Environment:
  BACKUP_MODE / MODE, SKIP_PG, SKIP_CK, NO_UPLOAD, DRY_RUN
  BACKUP_ROOT (./backups), RETENTION_DAYS (14), STAMP (UTC YYYYMMDD_HHMMSS)
  PG: PGHOST/HQ_PG_HOST, PGPORT/HQ_PG_PORT, PGUSER/HQ_PG_USER, PGPASSWORD/HQ_PG_PASSWORD, PGDATABASE/HQ_PG_DB
  CK: CH_URL/HQ_CLICKHOUSE_URL, CH_USER/HQ_CLICKHOUSE_USER, CH_PASSWORD/HQ_CLICKHOUSE_PASSWORD,
      CH_TABLES ("tick_local kline_local stock_daily stock_snapshot_latest stock_daily_indicator"),
      CK_SHADOW_DIR
  S3: S3_BUCKET, S3_PREFIX, S3_ENDPOINT_URL, S3_REGION, S3_SSE, S3_STORAGE_CLASS, S3_RETENTION_DAYS
  Alert: BACKUP_FAILURE_WEBHOOK / ALERT_WEBHOOK_URL
EOF
}

require_value() {
  local opt="$1"
  if [ "$#" -lt 2 ] || [ -z "${2:-}" ]; then
    echo "missing value for option: $opt" >&2
    exit 2
  fi
}

while [ $# -gt 0 ]; do
  case "$1" in
    --mode) require_value "$@"; MODE="$2"; shift 2 ;;
    --skip-pg) SKIP_PG=1; shift ;;
    --skip-ck) SKIP_CK=1; shift ;;
    --no-upload) NO_UPLOAD=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

case "$MODE" in
  full|basebackup) ;;
  *) echo "invalid --mode: $MODE (expected full|basebackup)" >&2; exit 2 ;;
esac

STAMP="${STAMP:-$(date -u +%Y%m%d_%H%M%S)}"
if [[ ! "$STAMP" =~ ^[A-Za-z0-9._-]+$ ]]; then
  echo "invalid STAMP (allowed: [A-Za-z0-9._-]+): $STAMP" >&2
  exit 2
fi
BACKUP_ROOT="${BACKUP_ROOT:-./backups}"
OUT_DIR="${BACKUP_ROOT%/}/${STAMP}"
RETENTION_DAYS="${RETENTION_DAYS:-14}"
S3_BUCKET="${S3_BUCKET:-}"
S3_PREFIX="${S3_PREFIX:-backups}"
S3_PREFIX="${S3_PREFIX%/}"
S3_ENDPOINT_URL="${S3_ENDPOINT_URL:-}"
S3_REGION="${S3_REGION:-${AWS_DEFAULT_REGION:-}}"
S3_SSE="${S3_SSE:-AES256}"
S3_STORAGE_CLASS="${S3_STORAGE_CLASS:-}"
S3_RETENTION_DAYS="${S3_RETENTION_DAYS:-$RETENTION_DAYS}"
FAILURE_WEBHOOK="${BACKUP_FAILURE_WEBHOOK:-${ALERT_WEBHOOK_URL:-}}"

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

notify_failure() {
  local rc="$1" line="$2"
  echo "[backup] FAILED rc=$rc line=$line stamp=$STAMP" >&2
  if [ -n "$FAILURE_WEBHOOK" ] && [ "$DRY_RUN" != "1" ]; then
    local payload
    payload="$(python3 -c 'import json, socket, sys; print(json.dumps({"source":"hq-backup","status":"failed","exit_code":int(sys.argv[1]),"stamp":sys.argv[2],"host":socket.gethostname(),"mode":sys.argv[3]}))' "$rc" "$STAMP" "$MODE")"
    curl -fsS -m 5 -X POST -H 'Content-Type: application/json' \
      --data "$payload" "$FAILURE_WEBHOOK" >/dev/null 2>&1 || true
  fi
}

on_error() {
  local rc=$? line="${1:-?}"
  trap - ERR
  notify_failure "$rc" "$line"
  exit "$rc"
}
trap 'on_error $LINENO' ERR

if [ "$SKIP_PG" != "1" ]; then
  PGHOST="${PGHOST:-${HQ_PG_HOST:-127.0.0.1}}"
  PGPORT="${PGPORT:-${HQ_PG_PORT:-23001}}"
  PGUSER="${PGUSER:-${HQ_PG_USER:-hqpush}}"
  PGPASSWORD="${PGPASSWORD:-${HQ_PG_PASSWORD:-}}"
  PGDATABASE="${PGDATABASE:-${HQ_PG_DB:-hqpush}}"
  DUMP_BIN="${DUMP_BIN:-pg_dump}"
  PG_BASEBACKUP_BIN="${PG_BASEBACKUP_BIN:-pg_basebackup}"
  export PGHOST PGPORT PGUSER PGPASSWORD PGDATABASE
fi
CH_URL="${CH_URL:-${HQ_CLICKHOUSE_URL:-http://127.0.0.1:23004}}"
CH_URL="${CH_URL%/}"
CH_USER="${CH_USER:-${HQ_CLICKHOUSE_USER:-hqpush}}"
CH_PASSWORD="${CH_PASSWORD:-${HQ_CLICKHOUSE_PASSWORD:-}}"
CH_TABLES="${CH_TABLES:-tick_local kline_local stock_daily stock_snapshot_latest stock_daily_indicator}"
CK_SHADOW_DIR="${CK_SHADOW_DIR:-}"

if [ "$DRY_RUN" = "1" ]; then
  cat <<EOF
[backup] dry-run plan:
  mode=$MODE skip_pg=$SKIP_PG skip_ck=$SKIP_CK no_upload=$NO_UPLOAD
  out_dir=$OUT_DIR retention_days=$RETENTION_DAYS
  pg_host=${PGHOST:-<skipped>} pg_port=${PGPORT:-<skipped>} pg_db=${PGDATABASE:-<skipped>}
  ck_url=$CH_URL ck_tables="$CH_TABLES" ck_shadow_dir=${CK_SHADOW_DIR:-<none>}
  s3_bucket=${S3_BUCKET:-<unset>} s3_prefix=$S3_PREFIX s3_retention_days=$S3_RETENTION_DAYS sse=$S3_SSE
  failure_webhook=${FAILURE_WEBHOOK:+<set>}
EOF
  exit 0
fi

if [ "$SKIP_PG" != "1" ]; then
  : "${PGPASSWORD:?PGPASSWORD (or HQ_PG_PASSWORD) required}"
fi

mkdir -p "$OUT_DIR"

# 1/3 PostgreSQL 18
if [ "$SKIP_PG" = "1" ]; then
  echo "[1/3] PostgreSQL skipped"
elif [ "$MODE" = "basebackup" ]; then
  echo "[1/3] pg_basebackup $PGDATABASE -> $OUT_DIR/pg_basebackup"
  command -v "$PG_BASEBACKUP_BIN" >/dev/null 2>&1 || { echo "missing $PG_BASEBACKUP_BIN" >&2; exit 127; }
  mkdir -p "$OUT_DIR/pg_basebackup"
  "$PG_BASEBACKUP_BIN" -D "$OUT_DIR/pg_basebackup" -Fp -Xs -P --checkpoint=fast
else
  echo "[1/3] pg_dump $PGDATABASE -> $OUT_DIR/pg_${PGDATABASE}.dump"
  command -v "$DUMP_BIN" >/dev/null 2>&1 || { echo "missing $DUMP_BIN" >&2; exit 127; }
  "$DUMP_BIN" -Fc --no-owner --no-privileges -f "$OUT_DIR/pg_${PGDATABASE}.dump" "$PGDATABASE"
fi

# 2/3 ClickHouse (fail hard on any table freeze error; never emit _SUCCESS on failure)
if [ "$SKIP_CK" = "1" ]; then
  echo "[2/3] ClickHouse skipped"
else
  freeze() {
    local t="$1"
    if [[ ! "$t" =~ ^[A-Za-z0-9_.]+$ ]]; then
      echo "invalid ClickHouse table name: $t" >&2
      return 1
    fi
    local sql="ALTER TABLE ${t} FREEZE WITH NAME 'bk_${STAMP}'"
    CH_USER="$CH_USER" CH_PASSWORD="$CH_PASSWORD" python3 -c '
import os
def esc(s): return s.replace("\\", "\\\\").replace("\"", "\\\"").replace("\r", "").replace("\n", "")
u = os.environ.get("CH_USER", "")
p = os.environ.get("CH_PASSWORD", "")
if u or p:
    print(f"user = \"{esc(u)}:{esc(p)}\"")
' | curl -fsS -m 30 --config - "$CH_URL/" --data-urlencode "query=${sql}"
  }

  echo "[2/3] ClickHouse FREEZE: $CH_TABLES (backup_name=bk_$STAMP)"
  : > "$OUT_DIR/clickhouse-freeze.txt"
  for t in $CH_TABLES; do
    freeze "$t"
    echo "  frozen: $t (backup_name=bk_$STAMP)"
    printf '%s\tbk_%s\n' "$t" "$STAMP" >> "$OUT_DIR/clickhouse-freeze.txt"
  done

  if [ -n "$CK_SHADOW_DIR" ] && [ -d "$CK_SHADOW_DIR/bk_$STAMP" ]; then
    echo "[2/3] pack ClickHouse shadow: $CK_SHADOW_DIR/bk_$STAMP"
    tar -C "$CK_SHADOW_DIR" -czf "$OUT_DIR/ck_shadow_bk_${STAMP}.tar.gz" "bk_$STAMP"
  elif [ -n "$CK_SHADOW_DIR" ]; then
    echo "  WARN: shadow dir $CK_SHADOW_DIR/bk_$STAMP not readable here; freeze stays on server" >&2
  fi
fi

# 3/3 Integrity manifest (JSON-escaped via Python)
echo "[3/3] write manifest & SHA256SUMS -> $OUT_DIR"
(
  cd "$OUT_DIR"
  : > SHA256SUMS
  while IFS= read -r rel; do
    printf '%s  %s\n' "$(sha256_file "$rel")" "$rel" >> SHA256SUMS
  done < <(find . -type f ! -name manifest.json ! -name SHA256SUMS ! -name _SUCCESS -print | sed 's|^\./||' | sort)
)

python3 - "$OUT_DIR" "$STAMP" "$MODE" "$SKIP_PG" "${PGDATABASE:-}" "$SKIP_CK" "${S3_BUCKET:+s3://${S3_BUCKET}/${S3_PREFIX}/${STAMP}}" <<'PY'
import datetime as dt
import json
import pathlib
import socket
import sys

out_dir = pathlib.Path(sys.argv[1])
files = []
for line in (out_dir / "SHA256SUMS").read_text(encoding="utf-8").splitlines():
    if not line.strip():
        continue
    checksum, rel = line.split("  ", 1)
    files.append({"path": rel, "sha256": checksum, "bytes": (out_dir / rel).stat().st_size})
manifest = {
    "stamp": sys.argv[2],
    "created_at": dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "hostname": socket.gethostname(),
    "mode": sys.argv[3],
    "pg_skipped": sys.argv[4] == "1",
    "pg_database": sys.argv[5],
    "ck_skipped": sys.argv[6] == "1",
    "s3_uri": sys.argv[7],
    "files": files,
}
(out_dir / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
PY

date -u +%Y-%m-%dT%H:%M:%SZ > "$OUT_DIR/_SUCCESS"

aws_cli() {
  if [ -n "$S3_ENDPOINT_URL" ] && [ -n "$S3_REGION" ]; then
    aws --endpoint-url "$S3_ENDPOINT_URL" --region "$S3_REGION" "$@"
  elif [ -n "$S3_ENDPOINT_URL" ]; then
    aws --endpoint-url "$S3_ENDPOINT_URL" "$@"
  elif [ -n "$S3_REGION" ]; then
    aws --region "$S3_REGION" "$@"
  else
    aws "$@"
  fi
}

upload_s3() {
  local uri="s3://${S3_BUCKET}/${S3_PREFIX}/${STAMP}"
  command -v aws >/dev/null 2>&1 || { echo "S3_BUCKET set but aws CLI is missing" >&2; exit 127; }
  local cp_args=(s3 cp --recursive "$OUT_DIR" "$uri/")
  [ -n "$S3_SSE" ] && cp_args+=(--sse "$S3_SSE")
  [ -n "$S3_STORAGE_CLASS" ] && cp_args+=(--storage-class "$S3_STORAGE_CLASS")
  echo "[s3] upload $OUT_DIR -> $uri/"
  aws_cli "${cp_args[@]}"
}

stamp_cutoff() {
  local days="$1"
  if date -u -d "@0" +%s >/dev/null 2>&1; then
    date -u -d "@$(( $(date -u +%s) - days * 86400 ))" +%Y%m%d_%H%M%S
  else
    date -u -v-"${days}"d +%Y%m%d_%H%M%S
  fi
}

prune_local() {
  local days="$RETENTION_DAYS"
  case "$days" in ''|*[!0-9]*) echo "[retention] invalid RETENTION_DAYS=$days; skip" >&2; return 0 ;; esac
  [ "$days" -gt 0 ] || return 0
  find "$BACKUP_ROOT" -mindepth 1 -maxdepth 1 -type d -name '20*_*' -mtime +"$days" \
    ! -path "$OUT_DIR" -print -exec rm -rf {} + 2>/dev/null || true
}

prune_s3() {
  local days="$S3_RETENTION_DAYS"
  case "$days" in ''|*[!0-9]*) return 0 ;; esac
  [ "$days" -gt 0 ] || return 0
  local base_prefix="${S3_PREFIX}/" cutoff prefixes
  cutoff="$(stamp_cutoff "$days")"
  prefixes="$(aws_cli s3api list-objects-v2 --bucket "$S3_BUCKET" --prefix "$base_prefix" \
    --delimiter / --query 'CommonPrefixes[].Prefix' --output text 2>/dev/null || true)"
  [ -n "$prefixes" ] || return 0
  for p in $prefixes; do
    local st
    st="$(basename "${p%/}")"
    case "$st" in
      20[0-9][0-9][0-9][0-9][0-9][0-9]_[0-9][0-9][0-9][0-9][0-9][0-9]) ;;
      *) continue ;;
    esac
    if [[ "$st" < "$cutoff" ]]; then
      aws_cli s3 rm "s3://${S3_BUCKET}/${p}" --recursive
    fi
  done
}

if [ "$NO_UPLOAD" = "1" ]; then
  echo "[s3] upload skipped (--no-upload)"
elif [ -n "$S3_BUCKET" ]; then
  upload_s3
  prune_s3
else
  echo "[s3] S3_BUCKET not set; artifact remains local at $OUT_DIR"
fi

prune_local
echo "backup done -> $OUT_DIR (stamp=$STAMP mode=$MODE)"

#!/usr/bin/env bash
# Database restore and recovery verification helper (PostgreSQL 18 + ClickHouse).
#
# Subcommands:
#   verify <backup-dir>                     Verify _SUCCESS marker and SHA256SUMS
#   pg <dump-file|backup-dir|s3-uri>        Restore logical dump with pg_restore
#   ck <backup-name> [--shadow-dir DIR]     Inspect local shadow dir and print attach steps
#   pitr --target-time <RFC3339>            Emit CloudNativePG PITR recovery Cluster manifest
#
# Credentials are read solely from environment variables.
# See docs/ops/runbooks/backup-restore.md.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/restore/restore.sh <command> [options]

Commands:
  verify <backup-dir>
      Verify backup bundle integrity (_SUCCESS marker + SHA256SUMS).
  pg <dump-file|backup-dir|s3-uri> [--clean] [--single-transaction]
      Restore a pg_dump -Fc artifact into PGDATABASE using pg_restore (--no-owner --no-privileges).
  ck <backup-name> [--shadow-dir DIR]
      Inspect a ClickHouse FREEZE shadow dir and print partition restore steps.
  pitr --target-time <RFC3339> [--name <recovery-cluster>] [--namespace ns-infra]
      Print a CloudNativePG recovery Cluster manifest for PITR.
  -h, --help
      Show this help message.
EOF
}

require_value() {
  local opt="$1"
  if [ "$#" -lt 2 ] || [ -z "${2:-}" ]; then
    echo "missing value for option: $opt" >&2
    exit 2
  fi
}

sha256_check() {
  local dir="$1"
  (
    cd "$dir"
    if command -v sha256sum >/dev/null 2>&1; then
      sha256sum -c SHA256SUMS
    elif command -v shasum >/dev/null 2>&1; then
      shasum -a 256 -c SHA256SUMS
    else
      echo "neither sha256sum nor shasum available" >&2
      exit 127
    fi
  )
}

cmd_verify() {
  local dir="${1:-}"
  [ -n "$dir" ] || { echo "verify: missing <backup-dir>" >&2; usage >&2; exit 2; }
  [ -d "$dir" ] || { echo "verify: not a directory: $dir" >&2; exit 1; }
  [ -f "$dir/_SUCCESS" ] || { echo "verify: missing _SUCCESS marker in $dir" >&2; exit 1; }
  [ -f "$dir/SHA256SUMS" ] || { echo "verify: missing SHA256SUMS in $dir" >&2; exit 1; }
  sha256_check "$dir"
  echo "[verify] OK: $dir (completed $(cat "$dir/_SUCCESS"))"
}

cmd_pg() {
  local src="${1:-}"
  shift || true
  [ -n "$src" ] || { echo "pg: missing <dump-file|backup-dir|s3-uri>" >&2; usage >&2; exit 2; }
  local clean=0 single_tx=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --clean) clean=1; shift ;;
      --single-transaction) single_tx=1; shift ;;
      -h|--help) usage; exit 0 ;;
      *) echo "pg: unknown option $1" >&2; exit 2 ;;
    esac
  done

  PGHOST="${PGHOST:-${HQ_PG_HOST:-127.0.0.1}}"
  PGPORT="${PGPORT:-${HQ_PG_PORT:-23001}}"
  PGUSER="${PGUSER:-${HQ_PG_USER:-hqpush}}"
  PGPASSWORD="${PGPASSWORD:-${HQ_PG_PASSWORD:-}}"
  PGDATABASE="${PGDATABASE:-${HQ_PG_DB:-hqpush}}"
  PG_RESTORE_BIN="${PG_RESTORE_BIN:-pg_restore}"
  : "${PGPASSWORD:?PGPASSWORD (or HQ_PG_PASSWORD) required}"
  export PGHOST PGPORT PGUSER PGPASSWORD PGDATABASE

  RESTORE_TMPDIR=""
  cleanup() { if [ -n "${RESTORE_TMPDIR:-}" ]; then rm -rf "$RESTORE_TMPDIR"; fi; }
  trap cleanup EXIT

  if [[ "$src" == s3://* ]]; then
    command -v aws >/dev/null 2>&1 || { echo "pg: aws CLI missing for s3 URI" >&2; exit 127; }
    RESTORE_TMPDIR="$(mktemp -d)"
    local s3dir target_name aws_region
    local -a s3_filters=(--exclude "*" --include "_SUCCESS" --include "SHA256SUMS" --include "manifest.json")
    if [[ "$src" == */ ]]; then
      s3dir="${src%/}"
      target_name=""
      s3_filters+=(--include "pg_*.dump")
    else
      s3dir="$(dirname "$src")"
      target_name="$(basename "$src")"
      if [[ "$target_name" == pg_*.dump || "$target_name" == *.dump ]]; then
        s3_filters+=(--include "$target_name")
      else
        s3dir="${src%/}"
        target_name=""
        s3_filters+=(--include "pg_*.dump")
      fi
    fi
    aws_region="${S3_REGION:-${AWS_DEFAULT_REGION:-}}"
    if [ -n "${S3_ENDPOINT_URL:-}" ] && [ -n "$aws_region" ]; then
      aws --endpoint-url "$S3_ENDPOINT_URL" --region "$aws_region" s3 cp --recursive "${s3_filters[@]}" "$s3dir/" "$RESTORE_TMPDIR/"
    elif [ -n "${S3_ENDPOINT_URL:-}" ]; then
      aws --endpoint-url "$S3_ENDPOINT_URL" s3 cp --recursive "${s3_filters[@]}" "$s3dir/" "$RESTORE_TMPDIR/"
    elif [ -n "$aws_region" ]; then
      aws --region "$aws_region" s3 cp --recursive "${s3_filters[@]}" "$s3dir/" "$RESTORE_TMPDIR/"
    else
      aws s3 cp --recursive "${s3_filters[@]}" "$s3dir/" "$RESTORE_TMPDIR/"
    fi
    [ -f "$RESTORE_TMPDIR/_SUCCESS" ] || { echo "verify: missing _SUCCESS marker in $RESTORE_TMPDIR" >&2; exit 1; }
    [ -f "$RESTORE_TMPDIR/SHA256SUMS" ] || { echo "verify: missing SHA256SUMS in $RESTORE_TMPDIR" >&2; exit 1; }
    if [ -z "$target_name" ]; then
      local cand
      cand="$(find "$RESTORE_TMPDIR" -maxdepth 1 -type f -name 'pg_*.dump' | sort | head -1)"
      [ -n "$cand" ] || { echo "pg: no pg_*.dump downloaded from $s3dir" >&2; exit 1; }
      target_name="$(basename "$cand")"
    fi
    python3 - "$RESTORE_TMPDIR" "$target_name" <<'PY'
import hashlib, pathlib, sys
root, name = pathlib.Path(sys.argv[1]), sys.argv[2]
expected = None
for line in (root / "SHA256SUMS").read_text(encoding="utf-8").splitlines():
    if not line.strip():
        continue
    digest, rel = line.split("  ", 1)
    if rel == name:
        expected = digest
        break
if expected is None:
    sys.exit(f"verify: {name} missing from SHA256SUMS")
target = root / name
if not target.is_file():
    sys.exit(f"verify: downloaded dump not found: {target}")
actual = hashlib.sha256(target.read_bytes()).hexdigest()
if actual != expected:
    sys.exit(f"verify: sha256 mismatch for {name}: expected {expected} got {actual}")
PY
    echo "[verify] OK: $RESTORE_TMPDIR/$target_name (completed $(cat "$RESTORE_TMPDIR/_SUCCESS"))"
    src="$RESTORE_TMPDIR/$target_name"
  elif [ -d "$src" ]; then
    if [ -f "$src/_SUCCESS" ] && [ -f "$src/SHA256SUMS" ]; then
      cmd_verify "$src"
    fi
    local cand
    cand="$(find "$src" -maxdepth 1 -type f -name 'pg_*.dump' | sort | head -1)"
    [ -n "$cand" ] || { echo "pg: no pg_*.dump in $src" >&2; exit 1; }
    src="$cand"
  fi
  [ -f "$src" ] || { echo "pg: dump file not found: $src" >&2; exit 1; }

  local args=(-v --exit-on-error --no-owner --no-privileges)
  if [ "$clean" = "1" ]; then
    args+=(--clean --if-exists)
  fi
  if [ "$single_tx" = "1" ]; then
    args+=(--single-transaction)
  fi

  echo "[restore] pg_restore $src -> ${PGUSER}@${PGHOST}:${PGPORT}/${PGDATABASE}"
  command -v "$PG_RESTORE_BIN" >/dev/null 2>&1 || { echo "missing $PG_RESTORE_BIN" >&2; exit 127; }
  "$PG_RESTORE_BIN" "${args[@]}" -h "$PGHOST" -p "$PGPORT" -U "$PGUSER" -d "$PGDATABASE" "$src"
  echo "[restore] PostgreSQL restore done"
}

cmd_ck() {
  local backup_name="${1:-}"
  shift || true
  [ -n "$backup_name" ] || { echo "ck: missing <backup-name>" >&2; usage >&2; exit 2; }
  if [[ ! "$backup_name" =~ ^[A-Za-z0-9._-]+$ ]]; then
    echo "ck: invalid backup name (allowed: [A-Za-z0-9._-]+): $backup_name" >&2
    exit 2
  fi
  local shadow_dir=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --shadow-dir) require_value "$@"; shadow_dir="$2"; shift 2 ;;
      -h|--help) usage; exit 0 ;;
      *) echo "ck: unknown option $1" >&2; exit 2 ;;
    esac
  done

  if [ -n "$shadow_dir" ] && [ -d "$shadow_dir/$backup_name" ]; then
    echo "[restore] shadow dir present: $shadow_dir/$backup_name"
    find "$shadow_dir/$backup_name" -maxdepth 2 -type f | head -20
  fi
  cat <<EOF
[restore] ClickHouse FREEZE restore steps (see docs/ops/runbooks/backup-restore.md):
  1) Locate hard-linked partition files under shadow/${backup_name}/ (or extract ck_shadow_${backup_name}.tar.gz).
  2) Copy/hard-link partitions into <table>/detached/<partition_id>/ and run:
       ALTER TABLE <db>.<table> ATTACH PARTITION '<partition_id>';
  3) Or restore from native S3 backup:
       RESTORE TABLE <db>.<table> AS <db>.<table> FROM Disk('s3_backup', '<path>');
EOF
  echo "[restore] CK restore guidance printed (no mutation performed)"
}

cmd_pitr() {
  local target_time="" name="pg-hq-recovery" namespace="ns-infra"
  while [ $# -gt 0 ]; do
    case "$1" in
      --target-time) require_value "$@"; target_time="$2"; shift 2 ;;
      --name) require_value "$@"; name="$2"; shift 2 ;;
      --namespace) require_value "$@"; namespace="$2"; shift 2 ;;
      -h|--help) usage; exit 0 ;;
      *) echo "pitr: unknown option $1" >&2; exit 2 ;;
    esac
  done
  [ -n "$target_time" ] || { echo "pitr: --target-time required (RFC3339)" >&2; exit 2; }
  local dest="${PITR_DESTINATION:-s3://hq-pg-backup/cnpg}"
  local src_cluster="${PITR_CLUSTER:-pg-hq}"
  cat <<EOF
# Generated by scripts/restore/restore.sh pitr (do not overwrite running ${src_cluster}):
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: ${name}
  namespace: ${namespace}
spec:
  instances: 1
  imageName: ghcr.io/cloudnative-pg/postgresql:18
  storage:
    size: 100Gi
  bootstrap:
    recovery:
      source: origin
      recoveryTarget:
        targetTime: "${target_time}"
      database: hqpush
      owner: hqpush
  externalClusters:
    - name: origin
      barmanObjectStore:
        destinationPath: ${dest}
        s3Credentials:
          accessKeyId: { name: backup-s3-credentials, key: access-key-id }
          secretAccessKey: { name: backup-s3-credentials, key: secret-access-key }
        wal: { compression: gzip }
        data: { compression: gzip }
EOF
  echo "# Verify: kubectl -n ${namespace} exec ${name}-1 -- psql -U hqpush -d hqpush -c 'select now(), count(*) from schema_migrations;'" >&2
}

CMD="${1:-}"
[ -n "$CMD" ] || { usage; exit 2; }
shift || true
case "$CMD" in
  verify) cmd_verify "$@" ;;
  pg) cmd_pg "$@" ;;
  ck) cmd_ck "$@" ;;
  pitr) cmd_pitr "$@" ;;
  -h|--help) usage ;;
  *) echo "unknown command: $CMD" >&2; usage >&2; exit 2 ;;
esac

#!/usr/bin/env bash
# 数据恢复与恢复演练脚本（docs/13 P0-5 / docs/ops/backup-restore.md）。
#
# 子命令：
#   verify <backup-dir>                     校验备份包完整性（_SUCCESS + SHA256SUMS）
#   pg <dump-file|backup-dir|s3-uri>        用 pg_restore 恢复逻辑全量到 PGDATABASE
#   ck <backup-name> [--shadow-dir DIR]     查询 ClickHouse backup_log 并打印/执行分区恢复指引
#   pitr --target-time <RFC3339>            输出 CloudNativePG 时间点恢复（PITR）恢复集群清单
#
# 凭据只从环境变量读取，脚本零默认密码字面量。
# 用法：
#   PGPASSWORD=... scripts/restore/restore.sh pg ./backups/<stamp>/pg_hqpush.dump [--clean] [--single-transaction]
#   scripts/restore/restore.sh verify ./backups/<stamp>
#   scripts/restore/restore.sh pg s3://hq-db-backup/postgres/logical/<stamp>/pg_hqpush.dump
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/restore/restore.sh <command> [options]

Commands:
  verify <backup-dir>
      Verify backup bundle integrity: _SUCCESS marker + SHA256SUMS (sha256sum/shasum).
  pg <dump-file|backup-dir|s3-uri> [--clean] [--single-transaction] [--no-owner]
      Restore a pg_dump -Fc artifact into PGDATABASE with pg_restore.
      Default target: PGHOST/PGPORT/PGUSER/PGPASSWORD/PGDATABASE (or HQ_PG_* env).
  ck <backup-name> [--shadow-dir DIR]
      Check ClickHouse FREEZE backup in system.backup_log and print restore/attach steps.
  pitr --target-time <RFC3339> [--name <recovery-cluster-name>] [--namespace ns-infra]
      Print a CloudNativePG recovery Cluster manifest for point-in-time recovery
      from the barmanObjectStore configured in deploy/k8s/40-stateful/operators-cr.yaml.
  -h, --help

Environment:
  PGHOST/HQ_PG_HOST(127.0.0.1) PGPORT/HQ_PG_PORT(23001) PGUSER/HQ_PG_USER(hqpush)
  PGPASSWORD/HQ_PG_PASSWORD(必填，pg 子命令) PGDATABASE/HQ_PG_DB(hqpush) PG_RESTORE_BIN(pg_restore)
  CH_URL(http://127.0.0.1:23004) CH_USER(hqpush) CH_PASSWORD(空则匿名)
  S3_ENDPOINT_URL / S3_REGION / AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (s3:// URI 时 aws CLI 读取)
  PITR_DESTINATION(s3://hq-pg-backup/cnpg) PITR_CLUSTER(pg-hq)
EOF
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
  [ -f "$dir/_SUCCESS" ] || { echo "verify: missing _SUCCESS marker in $dir (incomplete upload?)" >&2; exit 1; }
  [ -f "$dir/SHA256SUMS" ] || { echo "verify: missing SHA256SUMS in $dir" >&2; exit 1; }
  sha256_check "$dir"
  echo "[verify] OK: $dir (completed $(cat "$dir/_SUCCESS"))"
}

cmd_pg() {
  local src="${1:-}"
  shift || true
  [ -n "$src" ] || { echo "pg: missing <dump-file|backup-dir|s3-uri>" >&2; usage >&2; exit 2; }
  local clean=0 single_tx=0 no_owner=1
  while [ $# -gt 0 ]; do
    case "$1" in
      --clean) clean=1; shift ;;
      --single-transaction) single_tx=1; shift ;;
      --no-owner) no_owner=1; shift ;;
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
  cleanup() { [ -n "${RESTORE_TMPDIR:-}" ] && rm -rf "$RESTORE_TMPDIR"; }
  trap cleanup EXIT

  if [[ "$src" == s3://* ]]; then
    command -v aws >/dev/null 2>&1 || { echo "pg: aws CLI missing for s3 URI" >&2; exit 127; }
    RESTORE_TMPDIR="$(mktemp -d)"
    local s3dir
    s3dir="$(dirname "$src")"
    # 下载同目录整个备份包（含 manifest/SHA256SUMS/_SUCCESS）后校验再恢复
    aws_region="${S3_REGION:-${AWS_DEFAULT_REGION:-}}"
    if [ -n "${S3_ENDPOINT_URL:-}" ] && [ -n "$aws_region" ]; then
      aws --endpoint-url "$S3_ENDPOINT_URL" --region "$aws_region" s3 cp --recursive "$s3dir" "$RESTORE_TMPDIR/"
    elif [ -n "${S3_ENDPOINT_URL:-}" ]; then
      aws --endpoint-url "$S3_ENDPOINT_URL" s3 cp --recursive "$s3dir" "$RESTORE_TMPDIR/"
    elif [ -n "$aws_region" ]; then
      aws --region "$aws_region" s3 cp --recursive "$s3dir" "$RESTORE_TMPDIR/"
    else
      aws s3 cp --recursive "$s3dir" "$RESTORE_TMPDIR/"
    fi
    cmd_verify "$RESTORE_TMPDIR"
    src="$RESTORE_TMPDIR/$(basename "$src")"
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

  local args=(-v ON_ERROR_STOP=1 --exit-on-error)
  if [ "$no_owner" = "1" ]; then
    args+=(--no-owner --no-privileges)
  fi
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
  [ -n "$backup_name" ] || { echo "ck: missing <backup-name> (e.g. bk_20260101_020000)" >&2; usage >&2; exit 2; }
  local shadow_dir=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --shadow-dir) shadow_dir="${2:-}"; shift 2 ;;
      *) echo "ck: unknown option $1" >&2; exit 2 ;;
    esac
  done
  CH_URL="${CH_URL:-${HQ_CLICKHOUSE_URL:-http://127.0.0.1:23004}}"
  CH_URL="${CH_URL%/}"
  CH_USER="${CH_USER:-${HQ_CLICKHOUSE_USER:-hqpush}}"
  CH_PASSWORD="${CH_PASSWORD:-${HQ_CLICKHOUSE_PASSWORD:-}}"

  ck_query() {
    local sql="$1"
    if [ -n "$CH_PASSWORD" ]; then
      curl -fsS -m 30 -u "$CH_USER:$CH_PASSWORD" "$CH_URL/" --data-binary "$sql"
    else
      curl -fsS -m 30 "$CH_URL/" --data-binary "$sql"
    fi
  }

  echo "[restore] query ClickHouse backup_log for $backup_name"
  ck_query "SELECT name, status, num_files, size, event_time FROM system.backup_log WHERE name = '${backup_name}' ORDER BY event_time DESC LIMIT 1 FORMAT TSV" || true

  if [ -n "$shadow_dir" ] && [ -d "$shadow_dir/$backup_name" ]; then
    echo "[restore] shadow dir present: $shadow_dir/$backup_name"
    find "$shadow_dir/$backup_name" -maxdepth 2 -type f | head -20
  fi
  cat <<EOF
[restore] ClickHouse FREEZE 恢复步骤（详见 docs/ops/backup-restore.md）：
  1) 在 CK 数据目录 shadow/${backup_name}/ 找到各表硬链接分区文件（或从对象存储解包 ck_shadow_${backup_name}.tar.gz 到 shadow/）；
  2) 将目标表所需分区复制/硬链接到 <table>/detached/<partition_id>/ 后执行：
       ALTER TABLE <db>.<table> ATTACH PARTITION '<partition_id>';
  3) 或用原生 BACKUP/RESTORE（需已配置 S3 disk/对象存储凭据）：
       RESTORE TABLE <db>.<table> AS <db>.<table> FROM Disk('s3_backup', '<path>');
EOF
  echo "[restore] CK restore guidance printed (no mutation performed)"
}

cmd_pitr() {
  local target_time="" name="pg-hq-recovery" namespace="ns-infra"
  while [ $# -gt 0 ]; do
    case "$1" in
      --target-time) target_time="${2:-}"; shift 2 ;;
      --name) name="${2:-}"; shift 2 ;;
      --namespace) namespace="${2:-}"; shift 2 ;;
      *) echo "pitr: unknown option $1" >&2; exit 2 ;;
    esac
  done
  [ -n "$target_time" ] || { echo "pitr: --target-time required (RFC3339, e.g. 2026-12-19T02:00:00Z)" >&2; exit 2; }
  local dest="${PITR_DESTINATION:-s3://hq-pg-backup/cnpg}"
  local src_cluster="${PITR_CLUSTER:-pg-hq}"
  cat <<EOF
# 由 scripts/restore/restore.sh pitr 生成（先停止/隔离原集群写入，应用后由 CNPG 从对象存储
# 恢复基线 + 回放 WAL 至目标时间；切勿覆盖正在运行的 ${src_cluster} 集群对象）：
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
  echo "# 校验：kubectl -n ${namespace} exec ${name}-1 -- psql -U hqpush -d hqpush -c 'select now(), count(*) from schema_migrations;'" >&2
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

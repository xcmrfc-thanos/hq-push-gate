#!/usr/bin/env bash
# 数据备份（docs/13 P0-5 / ADR-043 PostgreSQL 18 + ClickHouse）。
#
# 能力：
#   - PostgreSQL 18 逻辑全量：pg_dump -Fc 自定义压缩格式（一致性快照，支持并行 pg_restore）；
#   - PostgreSQL 18 物理基线：pg_basebackup -Fp -Xs（配合服务端 WAL 归档实现 PITR；
#     K8s/CloudNativePG 优先使用 deploy/k8s/30-jobs/backup.yaml 的 ScheduledBackup CR）；
#   - ClickHouse：ALTER TABLE ... FREEZE（本地硬链接快照，落盘在 CK 数据目录 shadow/ 下；
#     若脚本所在主机/容器可读 shadow 目录，可设 CK_SHADOW_DIR 一并打包）；
#   - 对象存储：配置 S3_BUCKET 后经 aws CLI 上传整包（含 manifest.json + SHA256SUMS + _SUCCESS），
#     支持 S3_ENDPOINT_URL / S3_SSE / S3_STORAGE_CLASS / S3_PREFIX；
#   - 保留策略：本地按 RETENTION_DAYS 清理旧时间戳目录；对象存储按 S3_RETENTION_DAYS
#     清理旧前缀（未配置 S3_RETENTION_DAYS 时沿用 RETENTION_DAYS，设为 0 关闭远端清理）；
#   - 失败告警钩子：设置 BACKUP_FAILURE_WEBHOOK（或 ALERT_WEBHOOK_URL）后，任何失败会 POST
#     JSON 到该 webhook；同时退出码非 0，K8s Job 指标由 kube_job_failed / kube_cronjob_* 告警覆盖。
#
# 凭据只从环境变量读取，脚本零默认密码字面量。
# 用法：
#   PGPASSWORD=... [BACKUP_ROOT=./backups] [S3_BUCKET=...] scripts/backup/backup.sh \
#     [--mode full|basebackup] [--skip-pg] [--skip-ck] [--no-upload] [--dry-run] [--help]
#
# 恢复见 scripts/restore/restore.sh 与 docs/ops/backup-restore.md。
set -euo pipefail

MODE="full" # full = pg_dump 逻辑备份；basebackup = pg_basebackup 物理基线（PITR）
SKIP_PG=0
SKIP_CK=0
NO_UPLOAD=0
DRY_RUN=0

usage() {
  cat <<'EOF'
Usage: scripts/backup/backup.sh [options]
  --mode full|basebackup   PostgreSQL backup mode (default: full)
                           full       = pg_dump -Fc logical dump
                           basebackup = pg_basebackup physical base for PITR
  --skip-pg                Skip PostgreSQL backup
  --skip-ck                Skip ClickHouse FREEZE
  --no-upload              Skip S3 upload even if S3_BUCKET is set
  --dry-run                Print resolved plan and exit without touching DB/S3
  -h, --help               Show this help

Environment:
  BACKUP_ROOT (./backups)  Local output root; artifacts go to $BACKUP_ROOT/<stamp>/
  RETENTION_DAYS (14)      Local retention window in days (0 disables pruning)
  STAMP                    Optional fixed timestamp (default: UTC YYYYMMDD_HHMMSS)
  PG: PGHOST/HQ_PG_HOST(127.0.0.1) PGPORT/HQ_PG_PORT(23001) PGUSER/HQ_PG_USER(hqpush)
      PGPASSWORD/HQ_PG_PASSWORD(必填，除非 --skip-pg) PGDATABASE/HQ_PG_DB(hqpush)
      DUMP_BIN(pg_dump) PG_BASEBACKUP_BIN(pg_basebackup)
  CK: CH_URL(http://127.0.0.1:23004) CH_USER(hqpush) CH_PASSWORD(空则匿名)
      CH_TABLES("tick_local kline_local stock_daily") CK_SHADOW_DIR(可选本地 shadow 根目录)
  S3: S3_BUCKET S3_PREFIX(backups) S3_ENDPOINT_URL S3_REGION S3_SSE(AES256) S3_STORAGE_CLASS
      S3_RETENTION_DAYS(默认同 RETENTION_DAYS) AWS_ACCESS_KEY_ID/AWS_SECRET_ACCESS_KEY(aws CLI 读取)
  Alert: BACKUP_FAILURE_WEBHOOK / ALERT_WEBHOOK_URL
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --mode) MODE="${2:-}"; shift 2 ;;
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
DRY_RUN="${DRY_RUN:-0}"
[ "$DRY_RUN" = "1" ] && DRY_RUN=1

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
    curl -fsS -m 5 -X POST -H 'Content-Type: application/json' \
      --data "{\"source\":\"hq-backup\",\"status\":\"failed\",\"exit_code\":${rc},\"stamp\":\"${STAMP}\",\"host\":\"$(hostname)\",\"mode\":\"${MODE}\"}" \
      "$FAILURE_WEBHOOK" >/dev/null 2>&1 || true
  fi
}

on_error() {
  local rc=$? line="${1:-?}"
  trap - ERR
  notify_failure "$rc" "$line"
  exit "$rc"
}
trap 'on_error $LINENO' ERR

# ---- 配置解析 ----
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
CH_PASSWORD="${CH_PASSWORD:-${HQ_CLICKHOUSE_PASSWORD:-}}" # 为空则匿名（dev 口径）
CH_TABLES="${CH_TABLES:-tick_local kline_local stock_daily}"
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
trap 'on_error $LINENO' ERR

# ---- 1/3 PostgreSQL 18 ----
if [ "$SKIP_PG" = "1" ]; then
  echo "[1/3] PostgreSQL skipped"
else
  if [ "$MODE" = "basebackup" ]; then
    echo "[1/3] pg_basebackup $PGDATABASE -> $OUT_DIR/pg_basebackup"
    command -v "$PG_BASEBACKUP_BIN" >/dev/null 2>&1 || { echo "missing $PG_BASEBACKUP_BIN" >&2; exit 127; }
    mkdir -p "$OUT_DIR/pg_basebackup"
    "$PG_BASEBACKUP_BIN" -D "$OUT_DIR/pg_basebackup" -Fp -Xs -P --checkpoint=fast
    echo "  NOTE: PITR requires WAL archiving on the server; in K8s prefer CloudNativePG ScheduledBackup."
  else
    echo "[1/3] pg_dump $PGDATABASE -> $OUT_DIR/pg_${PGDATABASE}.dump"
    command -v "$DUMP_BIN" >/dev/null 2>&1 || { echo "missing $DUMP_BIN" >&2; exit 127; }
    "$DUMP_BIN" -Fc --no-owner --no-privileges -f "$OUT_DIR/pg_${PGDATABASE}.dump" "$PGDATABASE"
  fi
fi

# ---- 2/3 ClickHouse ----
if [ "$SKIP_CK" = "1" ]; then
  echo "[2/3] ClickHouse skipped"
else
  freeze() {
    local t="$1"
    if [ -n "$CH_PASSWORD" ]; then
      curl -fsS -m 30 -u "$CH_USER:$CH_PASSWORD" "$CH_URL/" \
        --data-urlencode "query=ALTER TABLE $t FREEZE WITH NAME bk_$STAMP"
    else
      curl -fsS -m 30 "$CH_URL/" --data-urlencode "query=ALTER TABLE $t FREEZE WITH NAME bk_$STAMP"
    fi
  }

  echo "[2/3] ClickHouse FREEZE: $CH_TABLES (backup_name=bk_$STAMP)"
  : > "$OUT_DIR/clickhouse-freeze.txt"
  for t in $CH_TABLES; do
    if freeze "$t"; then
      echo "  frozen: $t (backup_name=bk_$STAMP)"
      echo "$t	bk_$STAMP" >> "$OUT_DIR/clickhouse-freeze.txt"
    fi
  done

  if [ -n "$CK_SHADOW_DIR" ] && [ -d "$CK_SHADOW_DIR/bk_$STAMP" ]; then
    echo "[2/3] pack ClickHouse shadow: $CK_SHADOW_DIR/bk_$STAMP"
    tar -C "$CK_SHADOW_DIR" -czf "$OUT_DIR/ck_shadow_bk_${STAMP}.tar.gz" "bk_$STAMP"
  elif [ -n "$CK_SHADOW_DIR" ]; then
    echo "  WARN: shadow dir $CK_SHADOW_DIR/bk_$STAMP not readable here; CK freeze remains on server data dir" >&2
  else
    echo "  NOTE: CK freeze 快照在 CK 数据目录 shadow/bk_$STAMP/；设置 CK_SHADOW_DIR 可随包归档或另行 rsync 至对象存储。"
  fi
fi

# ---- 3/3 完整性清单 ----
echo "[3/3] write manifest & SHA256SUMS -> $OUT_DIR"
(
  cd "$OUT_DIR"
  : > SHA256SUMS
  while IFS= read -r rel; do
    printf '%s  %s\n' "$(sha256_file "$rel")" "$rel" >> SHA256SUMS
  done < <(find . -maxdepth 2 -type f ! -name manifest.json ! -name SHA256SUMS ! -name _SUCCESS -print | sed 's|^\./||' | sort)
)

{
  printf '{\n'
  printf '  "stamp": "%s",\n' "$STAMP"
  printf '  "created_at": "%s",\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  printf '  "hostname": "%s",\n' "$(hostname)"
  printf '  "mode": "%s",\n' "$MODE"
  printf '  "pg_skipped": %s,\n' "$([ "$SKIP_PG" = "1" ] && echo true || echo false)"
  printf '  "pg_database": "%s",\n' "${PGDATABASE:-}"
  printf '  "ck_skipped": %s,\n' "$([ "$SKIP_CK" = "1" ] && echo true || echo false)"
  printf '  "s3_uri": "%s",\n' "${S3_BUCKET:+s3://${S3_BUCKET}/${S3_PREFIX}/${STAMP}}"
  printf '  "files": [\n'
  first=1
  while IFS= read -r line; do
    sum="${line%% *}"
    rel="${line#*  }"
    [ -n "$rel" ] || continue
    [ "$first" = "1" ] || printf ',\n'
    first=0
    printf '    {"path": "%s", "sha256": "%s", "bytes": %s}' "$rel" "$sum" "$(wc -c < "$OUT_DIR/$rel" | tr -d ' ')"
  done < "$OUT_DIR/SHA256SUMS"
  printf '\n  ]\n'
  printf '}\n'
} > "$OUT_DIR/manifest.json"
# _SUCCESS 最后写入：上传/恢复校验以该标记判断备份包完整
date -u +%Y-%m-%dT%H:%M:%SZ > "$OUT_DIR/_SUCCESS"

# ---- S3 上传与远端保留 ----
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
  case "$days" in ''|*[!0-9]*) echo "[retention] invalid RETENTION_DAYS=$days; skip local prune" >&2; return 0 ;; esac
  [ "$days" -gt 0 ] || return 0
  echo "[retention] prune local backups older than ${days}d under $BACKUP_ROOT"
  find "$BACKUP_ROOT" -mindepth 1 -maxdepth 1 -type d -name '20*_*' -mtime +"$days" \
    ! -path "$OUT_DIR" -print -exec rm -rf {} + 2>/dev/null || true
}

prune_s3() {
  local days="$S3_RETENTION_DAYS"
  case "$days" in ''|*[!0-9]*) return 0 ;; esac
  [ "$days" -gt 0 ] || return 0
  local base_prefix="${S3_PREFIX}/"
  local cutoff
  cutoff="$(stamp_cutoff "$days")"
  local prefixes
  prefixes="$(aws_cli s3api list-objects-v2 --bucket "$S3_BUCKET" --prefix "$base_prefix" \
    --delimiter / --query 'CommonPrefixes[].Prefix' --output text 2>/dev/null || true)"
  [ -n "$prefixes" ] || return 0
  for p in $prefixes; do
    local stamp
    stamp="$(basename "${p%/}")"
    case "$stamp" in
      20[0-9][0-9][0-9][0-9][0-9][0-9]_[0-9][0-9][0-9][0-9][0-9][0-9]) ;;
      *) continue ;;
    esac
    if [[ "$stamp" < "$cutoff" ]]; then
      echo "[retention] delete old s3 prefix s3://${S3_BUCKET}/${p}"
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

#!/usr/bin/env bash
# 数据备份（docs/12 §1.1 #16 / ADR-043 PostgreSQL 18）。
#   PostgreSQL: pg_dump -Fc 自定义压缩格式（一致性快照，支持并行 pg_restore）
#   ClickHouse: ALTER TABLE ... FREEZE（本地硬链接快照，落盘在 CK 数据目录 shadow/ 下）
# 恢复演练（每周，docs/08 §3.2）：
#   PG: PGPASSWORD=... pg_restore -h<host> -p<port> -U<user> -d<db> --clean --if-exists pg_<db>.dump
#   CK: freeze 产生的 shadow/bk_<stamp>/ 即分区硬链接，可 rsync 至 <table>/detached/ 后
#       ALTER TABLE <t> ATTACH PARTITION（按 backup_name 元数据恢复）。
# 用法：PGPASSWORD=... [BACKUP_DIR=...] [CH_PASSWORD=...] scripts/backup/backup.sh
# 凭据只从环境变量读取，脚本零默认密码字面量。
set -euo pipefail

STAMP="$(date +%Y%m%d_%H%M%S)"
OUT_DIR="${BACKUP_DIR:-./backups/$STAMP}"
mkdir -p "$OUT_DIR"

# ---- PostgreSQL 18 ----
PGHOST="${PGHOST:-${HQ_PG_HOST:-127.0.0.1}}"
PGPORT="${PGPORT:-${HQ_PG_PORT:-23001}}"
PGUSER="${PGUSER:-${HQ_PG_USER:-hqpush}}"
PGPASSWORD="${PGPASSWORD:-${HQ_PG_PASSWORD:-}}"
: "${PGPASSWORD:?PGPASSWORD (or HQ_PG_PASSWORD) required}"
PGDATABASE="${PGDATABASE:-${HQ_PG_DB:-hqpush}}"
DUMP_BIN="${DUMP_BIN:-pg_dump}"

export PGHOST PGPORT PGUSER PGPASSWORD PGDATABASE

echo "[1/2] pg_dump $PGDATABASE -> $OUT_DIR/pg_${PGDATABASE}.dump"
"$DUMP_BIN" -Fc --no-owner --no-privileges -f "$OUT_DIR/pg_${PGDATABASE}.dump" "$PGDATABASE"

# ---- ClickHouse ----
CH_URL="${CH_URL:-http://127.0.0.1:23004}"
CH_USER="${CH_USER:-hqpush}"
CH_PASSWORD="${CH_PASSWORD:-}"   # 空则匿名（dev 口径）
CH_TABLES="${CH_TABLES:-tick_local kline_local stock_daily}"

freeze() {
  local t="$1"
  if [ -n "$CH_PASSWORD" ]; then
    curl -fsS -u "$CH_USER:$CH_PASSWORD" "$CH_URL/" \
      --data-urlencode "query=ALTER TABLE $t FREEZE WITH NAME bk_$STAMP"
  else
    curl -fsS "$CH_URL/" --data-urlencode "query=ALTER TABLE $t FREEZE WITH NAME bk_$STAMP"
  fi
}

echo "[2/2] ClickHouse FREEZE: $CH_TABLES"
for t in $CH_TABLES; do
  freeze "$t" && echo "  frozen: $t (backup_name=bk_$STAMP)"
done

echo "backup done -> $OUT_DIR"
echo "NOTE: CK freeze 快照在 CK 数据目录 shadow/bk_$STAMP/，建议随后 rsync 到备份盘/对象存储。"

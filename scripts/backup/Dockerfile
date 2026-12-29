# 备份/恢复工具镜像（K8s 30-jobs/backup.yaml CronJob 使用）
# 构建上下文 = 仓库根：
#   docker build -f scripts/backup/Dockerfile -t ghcr.io/hqpush/db-backup:0.1.0 .
# 仅包含备份所需客户端，不包含任何凭据；凭据由 K8s Secret 注入。
FROM postgres:18-alpine@sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5

RUN apk add --no-cache \
    bash curl aws-cli coreutils tar gzip ca-certificates tzdata python3 \
 && adduser -D -u 10001 -h /app backup \
 && mkdir -p /app /backups \
 && chown -R 10001:10001 /app /backups

WORKDIR /app
COPY scripts/backup/backup.sh /app/backup.sh
COPY scripts/restore/restore.sh /app/restore.sh
RUN chmod +x /app/backup.sh /app/restore.sh

ENV HOME=/tmp TZ=Asia/Shanghai
USER 10001
ENTRYPOINT ["/app/backup.sh"]

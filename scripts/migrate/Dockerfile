# 数据库迁移镜像（K8s 30-jobs/migrate-job.yaml 与 CI 使用）
# 构建上下文 = 仓库根：
#   docker build -f scripts/migrate/Dockerfile -t ghcr.io/hqpush/db-migrate:0.1.0 .
# 镜像内含 migrations/ 全量 SQL 与 apply.sh/verify_migrations.py，不含任何凭据。
FROM postgres:18-alpine@sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5

RUN apk add --no-cache bash curl python3 coreutils ca-certificates tzdata \
 && adduser -D -u 10002 -h /app migrate \
 && mkdir -p /app/migrations /app/scripts/migrate \
 && chown -R 10002:10002 /app

COPY --chown=10002:10002 migrations /app/migrations
COPY --chown=10002:10002 VERSION CHANGELOG.md /app/
COPY --chown=10002:10002 scripts/migrate/apply.sh scripts/migrate/verify_migrations.py /app/scripts/migrate/
RUN chmod +x /app/scripts/migrate/apply.sh /app/scripts/migrate/verify_migrations.py

ENV HOME=/tmp TZ=Asia/Shanghai
USER 10002
WORKDIR /app
ENTRYPOINT ["/app/scripts/migrate/apply.sh"]

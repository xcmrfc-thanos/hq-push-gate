# 状态页/维护页镜像（K8s 50-edge/status-page.yaml 使用）
# 构建上下文 = 仓库根：
#   docker build -f deploy/status-page/Dockerfile -t ghcr.io/hqpush/status-page:0.1.0 .
FROM caddy:2-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0

COPY deploy/status-page/Caddyfile /etc/caddy/Caddyfile
COPY deploy/status-page/index.html deploy/status-page/maintenance.html /srv/
RUN mkdir -p /srv/flags /data /config \
 && chown -R 10001:10001 /srv /data /config \
 && printf 'false\n' > /srv/flags/maintenance \
 && printf '所有系统运行正常。\n' > /srv/flags/message \
 && chown -R 10001:10001 /srv/flags

USER 10001
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1

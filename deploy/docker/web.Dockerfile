# Web 镜像（pc-web + h5，同一个 Caddy 托管；admin 仅内网 dev 运行，不进镜像）
# 构建上下文 = 仓库根：docker build -f deploy/docker/web.Dockerfile -t hqpush/web:1.0.0 .
FROM node:24-alpine@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS deps
WORKDIR /build
COPY web/package.json web/package-lock.json ./
COPY web/packages/shared/package.json packages/shared/
COPY web/packages/api-client/package.json packages/api-client/
COPY web/packages/web-core/package.json packages/web-core/
COPY web/apps/pc-web/package.json apps/pc-web/
COPY web/apps/h5/package.json apps/h5/
COPY web/apps/admin/package.json apps/admin/
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund

FROM deps AS builder
COPY web/tsconfig.base.json ./
COPY web/packages packages
COPY web/apps apps
RUN npm run build:pc && npm run build:h5 \
 && mkdir -p /out && cp -r apps/pc-web/dist/. /out/ && cp -r apps/h5/dist /out/h5

FROM caddy:2-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0
ARG CADDY_SHUTDOWN_DELAY=15s
ARG CADDY_GRACE_PERIOD=5s
ENV CADDY_SHUTDOWN_DELAY=${CADDY_SHUTDOWN_DELAY} CADDY_GRACE_PERIOD=${CADDY_GRACE_PERIOD}
COPY --from=builder /out /srv
COPY deploy/web/Caddyfile /etc/caddy/Caddyfile
RUN mkdir -p /data /config && chown -R 10001:10001 /data /config
USER 10001
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1

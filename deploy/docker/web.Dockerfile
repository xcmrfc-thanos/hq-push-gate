# Web 镜像（pc-web + h5，同一个 Caddy 托管；admin 仅内网 dev 运行，不进镜像）
# 构建上下文 = 仓库根：docker build -f deploy/docker/web.Dockerfile -t hqpush/web:0.1.0 .
FROM node:26-alpine@sha256:5f34ae846dc28d3666d2929d94301a3cf79ca946c36f467525ee869dfb171e33 AS deps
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
USER 10001
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1

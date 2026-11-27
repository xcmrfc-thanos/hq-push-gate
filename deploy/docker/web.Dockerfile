# Web 镜像（pc-web + h5，同一个 Caddy 托管；admin 仅内网 dev 运行，不进镜像）
# 构建上下文 = 仓库根：docker build -f deploy/docker/web.Dockerfile -t hqpush/web:0.1.0 .
ARG NODE_VERSION=24

FROM node:${NODE_VERSION}-alpine AS deps
WORKDIR /build
COPY package.json package-lock.json ./
COPY packages/shared/package.json packages/shared/
COPY packages/api-client/package.json packages/api-client/
COPY packages/web-core/package.json packages/web-core/
COPY apps/pc-web/package.json apps/pc-web/
COPY apps/h5/package.json apps/h5/
COPY apps/admin/package.json apps/admin/
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund

FROM deps AS builder
COPY tsconfig.base.json ./
COPY packages packages
COPY apps apps
RUN npm run build:pc && npm run build:h5 \
 && mkdir -p /out && cp -r apps/pc-web/dist/. /out/ && cp -r apps/h5/dist /out/h5

FROM caddy:2-alpine
ARG CADDY_SHUTDOWN_DELAY=15s
ARG CADDY_GRACE_PERIOD=5s
ENV CADDY_SHUTDOWN_DELAY=${CADDY_SHUTDOWN_DELAY} CADDY_GRACE_PERIOD=${CADDY_GRACE_PERIOD}
COPY --from=builder /out /srv
COPY deploy/web/Caddyfile /etc/caddy/Caddyfile
USER 10001
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1

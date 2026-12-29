# 构建上下文 = 仓库根（monorepo 单 module）；服务经 CMD_PATH 指定
# docker build -f deploy/docker/go.Dockerfile --build-arg CMD_PATH=services/hq-gateway/cmd/hq-gateway -t hqpush/hq-gateway:1.0.0 .
FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
ARG CMD_PATH
ARG GOPROXY=https://proxy.golang.org,direct
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    GOPROXY=${GOPROXY} go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    GOPROXY=${GOPROXY} CGO_ENABLED=0 go build -o /out/app ./${CMD_PATH}

FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2
ARG HEALTH_PORT=23021
# 各 Go 服务端口：hq-gateway(23021)/quote-push(23022)/notify(23023)/ws-gateway(23024)/outbox-publisher(23025)/ingest-worker(23027)/rum-collector(23043)
ENV HEALTH_PORT=${HEALTH_PORT}
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 app
COPY --from=build /out/app /app
USER app
HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
    CMD wget -qO- "http://127.0.0.1:${HEALTH_PORT}/healthz" >/dev/null 2>&1 || exit 1
ENTRYPOINT ["/app"]

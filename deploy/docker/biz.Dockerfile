# biz-service：宿主机 mvn package 后 COPY（构建上下文 = 仓库根）
# docker build -f deploy/docker/biz.Dockerfile -t hqpush/biz-service:1.0.0 .
FROM eclipse-temurin:21-jre@sha256:29a28010cbba870b62ada5c495c258393aef8476c9ba886059de4901024bbd6b
WORKDIR /app
# OpenTelemetry Java Agent（版本与 SHA-256 来自官方 v2.34.0 Release checksums.txt 实测校验）
ARG OTEL_AGENT_VERSION=2.34.0
ARG OTEL_AGENT_SHA256=da44154cea128257779c8a782b9651fd7c0c6aa177cd3810f9a867ac8509555d
RUN curl -fsSL -o /app/opentelemetry-javaagent.jar \
      "https://github.com/open-telemetry/opentelemetry-java-instrumentation/releases/download/v${OTEL_AGENT_VERSION}/opentelemetry-javaagent.jar" \
    && echo "${OTEL_AGENT_SHA256}  /app/opentelemetry-javaagent.jar" | sha256sum -c - \
    && chmod 0444 /app/opentelemetry-javaagent.jar
COPY services/biz-service/target/biz-service-1.0.0.jar app.jar
USER 10001
# 本机无 Collector 时默认关闭导出不报错；K8s/Compose 注入 OTEL_SDK_DISABLED=false + OTEL_EXPORTER_OTLP_ENDPOINT 即生效
ENV HOME=/tmp \
    OTEL_SDK_DISABLED=true \
    JAVA_TOOL_OPTIONS="-javaagent:/app/opentelemetry-javaagent.jar -XX:MaxRAMPercentage=65.0"
EXPOSE 23026
HEALTHCHECK --interval=15s --timeout=3s --start-period=30s --retries=3 \
    CMD curl -fsS http://127.0.0.1:23026/healthz >/dev/null || exit 1
ENTRYPOINT ["java", "-jar", "app.jar"]

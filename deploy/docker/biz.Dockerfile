# biz-service：宿主机 mvn package 后 COPY（构建上下文 = 仓库根）
# docker build -f deploy/docker/biz.Dockerfile -t hqpush/biz-service:0.1.0 .
FROM eclipse-temurin:25-jre@sha256:daac5882d913911e9e6a8636545b89fa774963a97a2f18f57825d288246ff15a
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
ENV OTEL_SDK_DISABLED=true \
    JAVA_TOOL_OPTIONS="-javaagent:/app/opentelemetry-javaagent.jar"
EXPOSE 23026
ENTRYPOINT ["java", "-jar", "app.jar"]

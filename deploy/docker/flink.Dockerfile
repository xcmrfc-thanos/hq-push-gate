# flink-jobs：宿主机 mvn package 后 COPY（构建上下文 = 仓库根）
# docker build -f deploy/docker/flink.Dockerfile -t hqpush/flink-jobs:0.1.0 .
FROM flink:2.3-java21@sha256:62722dcb41153c6bc260e434dbe642ac05195734eef889963018f0ed39c27adf
USER root
COPY services/flink/target/flink-rules-1.0.0.jar /opt/flink/usrlib/flink-rules-1.0.0.jar
RUN mkdir -p /opt/flink/plugins/metrics-prometheus \
    && cp /opt/flink/opt/flink-metrics-prometheus-*.jar /opt/flink/plugins/metrics-prometheus/ \
    && chown -R flink:flink /opt/flink/usrlib /opt/flink/plugins/metrics-prometheus
USER flink

# ai-query：FastAPI 自然语言选股与策略雷达服务
# docker build -f deploy/docker/ai.Dockerfile -t hqpush/ai-query:1.0.0 .
FROM python:3.13-slim@sha256:608ead88b4be5e5f73e861b3fc7cc07076c9565a907051140a252e4d7be36534
WORKDIR /app
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd -g 10001 app \
    && useradd -u 10001 -g 10001 -d /tmp -s /usr/sbin/nologin app
COPY services/ai-query/requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY services/ai-query/app ./app
COPY scripts/_lib ./scripts/_lib
ENV HOME=/tmp
USER 10001:10001
EXPOSE 23041
HEALTHCHECK --interval=15s --timeout=3s --start-period=15s --retries=3 \
    CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:23041/healthz', timeout=2)" || exit 1
CMD ["sh", "-c", "exec uvicorn app.main:app --host 0.0.0.0 --port 23041 --workers ${AI_WORKERS:-2} --limit-concurrency 200 --timeout-keep-alive 30 --timeout-graceful-shutdown 15"]

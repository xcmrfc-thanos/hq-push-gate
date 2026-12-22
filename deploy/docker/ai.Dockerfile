# ai-query：docs/08 §4.3 FastAPI 服务
# docker build -f deploy/docker/ai.Dockerfile -t hqpush/ai-query:0.1.0 .
FROM python:3.13-slim@sha256:608ead88b4be5e5f73e861b3fc7cc07076c9565a907051140a252e4d7be36534
WORKDIR /app
COPY services/ai-query/requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY services/ai-query/app ./app
USER 10001
EXPOSE 23041
CMD ["uvicorn", "app.main:app", "--host", "0.0.0.0", "--port", "23041"]

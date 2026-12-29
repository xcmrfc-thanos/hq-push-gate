# ai-query：docs/08 §4.3 FastAPI 服务
# docker build -f deploy/docker/ai.Dockerfile -t hqpush/ai-query:0.1.0 .
FROM python:3.15-slim@sha256:0f67aa500f18586fe4e9bb124c4431661e28e5254fddab76027fc8b8fc751b8a
WORKDIR /app
COPY services/ai-query/requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY services/ai-query/app ./app
USER 10001
EXPOSE 23041
CMD ["uvicorn", "app.main:app", "--host", "0.0.0.0", "--port", "23041"]

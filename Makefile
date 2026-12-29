# hq-push-gate cross-service Makefile entrypoints (v1.0.0)

SHELL := /bin/bash
GO := go
BOOTSTRAP ?= localhost:9092
# 安全扫描工具固定版本；升级时同步 .github/workflows/ci.yml
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.10.0
OSV_SCANNER := github.com/google/osv-scanner/v2/cmd/osv-scanner@v2.7.1

.PHONY: proto-gen proto-lint build rule-core-build rule-core-test biz-build flink-build flink-submit web-install web-build web-dev-pc web-dev-h5 web-dev-admin web-check web-image setup fmt fmt-check tidy-check audit audit-go audit-web audit-py audit-java vet test check migrate-pg migrate-ck migrate-all migrate-status migrate-verify release-check sync-meta compute-indicators up down ps up-lite down-lite run-hq-gateway run-quote-push run-notify run-ws-gateway run-ingest-worker run-outbox-publisher run-ai-query run-tick-source bench-ws k8s-check chaos-validate load-tick-source load-ws-bench

## 代码生成：.proto -> Go（buf + protoc-gen-go，无需 protoc）
proto-gen:
	cd proto && export PATH=$$PATH:$$($(GO) env GOPATH)/bin && buf generate

proto-lint:
	cd proto && export PATH=$$PATH:$$($(GO) env GOPATH)/bin && buf lint

## 构建全部 Go 服务
build:
	$(GO) build ./...

## 构建 Java 模块（需 JDK 21：JAVA_HOME 指向 jdk-21；biz/flink 依赖 rule-core）
rule-core-build:
	cd services/rule-core && mvn -q -DskipTests install

rule-core-test:
	cd services/rule-core && mvn -q test

biz-build: rule-core-build
	cd services/biz-service && mvn -q -DskipTests package

flink-build: rule-core-build
	cd services/flink && mvn -q -DskipTests package

flink-submit: flink-build
	docker compose -f deploy/docker-compose.yml exec flink-jobmanager \
		/opt/flink/bin/flink run -d -c com.hqpush.flink.job.TickRuleJob /tmp/flink-rules.jar || true
	@echo "提示：先将 services/flink/target/flink-rules-1.0.0.jar 拷入 jobmanager 容器（docker cp）"

## 前端（web/ 独立 npm workspaces：packages + apps）
web-install:
	cd web && npm install --no-audit --no-fund

web-build: web-install
	cd web && npm run build

web-dev-pc:
	cd web && npm run dev --workspace apps/pc-web
web-dev-h5:
	cd web && npm run dev --workspace apps/h5
web-dev-admin:
	cd web && npm run dev --workspace apps/admin
web-check:
	cd web && npm run check && npm run typecheck && npm test
web-image:
	docker build -f deploy/docker/web.Dockerfile -t hqpush/web:1.0.0 .

## 开发环境：安装仓库内 git hooks（.githooks/pre-commit：gofmt / Biome / 拒绝凭据文件）
setup:
	git config --local core.hooksPath .githooks
	.githooks/pre-commit --dry-run

## 格式化 / 格式检查（Go=gofmt，前端=Biome；Java/Python 暂无格式化工具）
fmt:
	gofmt -w $$(git ls-files '*.go')
	cd web && npm run format

fmt-check:
	@out="$$(gofmt -l $$(git ls-files '*.go'))"; if [ -n "$$out" ]; then echo "未 gofmt：$$out"; exit 1; fi
	cd web && npm run check

tidy-check:
	$(GO) mod tidy -diff

## 依赖漏洞扫描（Go / 前端生产依赖 / Python / Java）
audit: audit-go audit-web audit-py audit-java

audit-go:
	$(GO) run $(GOVULNCHECK) ./...

audit-web:
	cd web && npm audit --omit=dev --audit-level=high

audit-py:
	uvx pip-audit -r services/ai-query/requirements.txt

audit-java:
	$(GO) run $(OSV_SCANNER) scan source -r services/biz-service services/flink

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

## 本地提交前最低门槛：契约 lint + 格式 + go.mod 整洁 + 迁移/版本校验 + Go vet/test
check: proto-lint fmt-check tidy-check release-check vet test

## 数据库版本化迁移与发版元校验（docs/12 §1.1 #17 / ADR-043）
migrate-pg:
	bash scripts/migrate/apply.sh --target pg
migrate-ck:
	bash scripts/migrate/apply.sh --target ck
migrate-all:
	bash scripts/migrate/apply.sh --target all
migrate-status:
	bash scripts/migrate/apply.sh --target all --status
migrate-verify:
	bash scripts/migrate/apply.sh --target all --verify
release-check:
	python3 scripts/migrate/verify_migrations.py
	python3 scripts/docs/check-links.py
	python3 scripts/security/check-file-lines.py
	python3 scripts/security/check-clean-v1.py
	python3 scripts/security/check-pg-bool-sql.py
	python3 scripts/security/check-apisix-sync.py
	python3 scripts/security/check-prom-metrics.py
	diff -ru proto/hq/v1 services/flink/src/main/proto/hq/v1
	bash -n $$(find . -name '*.sh' -not -path './.git/*' | sort) .githooks/pre-commit

## 选股数据宽表日常同步（基本面/资金流/概念 + 收盘技术指标）
sync-meta:
	python3 scripts/backfill/sync_symbol_meta.py
compute-indicators:
	python3 scripts/daily/compute_daily_indicators.py --days 1

## 本地开发环境（PostgreSQL 18/Redis 8/Kafka/CK；flink、obs 用 profile 开启）
up:
	docker compose -f deploy/docker-compose.yml up -d
down:
	docker compose -f deploy/docker-compose.yml down
ps:
	docker compose -f deploy/docker-compose.yml ps

## 4C8G 单机轻量模式（仅 PG 18 + Redis 8 + CK，见 deploy/LITE-单机轻量部署指南.md）
up-lite:
	docker compose -f deploy/docker-compose.lite.yml up -d
down-lite:
	docker compose -f deploy/docker-compose.lite.yml down

## 本地运行各服务
run-hq-gateway:
	$(GO) run ./services/hq-gateway/cmd/hq-gateway
run-quote-push:
	$(GO) run ./services/quote-push/cmd/quote-push
run-notify:
	$(GO) run ./services/notify/cmd/notify
run-ws-gateway:
	$(GO) run ./services/ws-gateway/cmd/ws-gateway
run-ingest-worker:
	$(GO) run ./services/ingest-worker/cmd/ingest-worker
run-outbox-publisher:
	$(GO) run ./services/outbox-publisher/cmd/outbox-publisher
run-ai-query:
	cd services/ai-query && python3 -m uvicorn app.main:app --host 127.0.0.1 --port 23041

## 压测
run-tick-source:
	$(GO) run ./scripts/bench/tick-source/cmd/tick-source
bench-ws:
	$(GO) run ./scripts/bench/ws-bench/cmd/ws-bench

## K8s 清单加固/渲染与混沌校验
k8s-check:
	python3 scripts/security/check-k8s-hardening.py
	kubectl kustomize deploy/k8s/00-platform >/dev/null
	kubectl kustomize deploy/k8s/10-config >/dev/null
	kubectl kustomize deploy/k8s/20-workloads >/dev/null
	kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/30-jobs >/dev/null
	kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/40-stateful >/dev/null
	kubectl kustomize deploy/k8s/40-obs-local >/dev/null
	kubectl kustomize deploy/k8s/50-edge >/dev/null
	kubectl kustomize deploy/k8s/overlays/dev-desktop >/dev/null
	kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/staging >/dev/null
	kubectl kustomize --load-restrictor=LoadRestrictionsNone deploy/k8s/overlays/prod >/dev/null
	kubectl kustomize deploy/k8s/chaos >/dev/null
chaos-validate:
	kubectl kustomize deploy/k8s/chaos >/dev/null

## 压测脚本入口（docs/ops/load-test.md）
load-tick-source:
	bash scripts/load/run-tick-source.sh
load-ws-bench:
	bash scripts/load/run-ws-bench.sh

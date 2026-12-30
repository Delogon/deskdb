SHELL := /bin/sh
.DEFAULT_GOAL := help

# Pinned tool versions, also used by CI.
GOLANGCI_LINT_VERSION := v2.15.0

ENV := set -a; . ./scripts/env.sh; set +a;

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}'

.PHONY: deps
deps: ## Install server and web dependencies
	go mod download
	pnpm install --frozen-lockfile

.PHONY: dev
dev: db-up ## Build the server, apply migrations, run API and web app
	./scripts/dev.sh

.PHONY: db-up
db-up: ## Start the development PostgreSQL 19 container
	PG_PORT=$(PG_PORT) ./scripts/dev-postgres.sh up

.PHONY: db-down
db-down: ## Stop the development PostgreSQL container (data is kept)
	./scripts/dev-postgres.sh down

.PHONY: db-reset
db-reset: ## Remove the development PostgreSQL container and its data
	./scripts/dev-postgres.sh reset

.PHONY: db-psql
db-psql: ## Open psql in the development container, or run `make db-psql SQL="..."`
	./scripts/dev-postgres.sh psql "$(SQL)"

.PHONY: db-test
db-test: db-up ## Create the empty test database used by integration tests
	./scripts/dev-test-db.sh

.PHONY: migrate
migrate: ## Apply database migrations
	go run ./cmd/deskdb migrate

.PHONY: gen-api
gen-api: ## Regenerate the OpenAPI document and the TypeScript client
	./scripts/gen-api.sh

.PHONY: build
build: ## Build the server binary with the web app embedded
	pnpm install --frozen-lockfile
	pnpm gen:api
	pnpm -r build
	mkdir -p bin internal/webui/dist
	rm -rf internal/webui/dist/*
	touch internal/webui/dist/.keep
	cp -R web/dist/. internal/webui/dist/
	./scripts/compress-web.sh internal/webui/dist
	CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o bin/deskdb ./cmd/deskdb
	rm -rf internal/webui/dist/*
	touch internal/webui/dist/.keep
	./scripts/check-binary-size.sh bin/deskdb

.PHONY: lint
lint: lint-server lint-web ## Run all linters

.PHONY: lint-server
lint-server: ## go vet, staticcheck, errcheck and friends through golangci-lint
	@# `go run pkg@version` would otherwise build with the Go installed on the
	@# machine, which may be older than this module's toolchain.
	GOTOOLCHAIN=$$(go env GOVERSION) go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...

.PHONY: lint-web
lint-web: ## Biome and TypeScript type check
	pnpm lint
	pnpm typecheck

.PHONY: test
test: test-server test-web ## Run server and web tests

.PHONY: test-server
test-server: ## Run Go unit and integration tests with the race detector (integration in 4 parallel shards)
	./scripts/test-go.sh 4

.PHONY: test-web
test-web: ## Run web unit tests
	pnpm test

.PHONY: eval-agents
eval-agents: db-test ## Let a real model work through the agent evaluation tasks (set DESKDB_EVAL_ENDPOINT, DESKDB_EVAL_KEY, DESKDB_EVAL_MODEL; DESKDB_EVAL_ONLY=05 limits it)
	@test -n "$$DESKDB_EVAL_ENDPOINT" || { echo "Set DESKDB_EVAL_ENDPOINT (an OpenAI-compatible base address that supports tool calling), DESKDB_EVAL_KEY and DESKDB_EVAL_MODEL. See docs/MCP.md, How the tools are evaluated."; exit 1; }
	$(ENV) go test -count=1 -timeout 90m -run '^TestAgentEvalLive$$' -v ./internal/integration

.PHONY: precheck
precheck: ## Before you push: the CI checks that fail most (lint, generated files, docs, web, all Go tests)
	./scripts/precheck.sh $(ARGS)

.PHONY: precheck-quick
precheck-quick: ## precheck without the integration tests (minutes)
	./scripts/precheck.sh --quick $(ARGS)

.PHONY: e2e
e2e: ## Build everything and run the Playwright end-to-end tests
	./scripts/e2e.sh

.PHONY: image
image: ## Build the container image locally
	@arch=$$(docker info --format '{{.Architecture}}' 2>/dev/null || uname -m); \
	case "$$arch" in aarch64|arm64) arch=arm64 ;; x86_64|amd64) arch=amd64 ;; esac; \
	docker build --build-arg BUILDPLATFORM="linux/$$arch" --build-arg TARGETARCH="$$arch" -f deploy/Dockerfile -t deskdb:dev .

.PHONY: clean
clean: ## Remove build output
	rm -rf bin tmp web/dist web/test-results web/playwright-report

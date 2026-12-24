.DEFAULT_GOAL := help
.PHONY: help build test lint fmt scan hooks check run generate generate-check run-worker run-scheduler

help: ## List targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-8s %s\n", $$1, $$2}'

build: ## Build all packages into ./bin
	go build -o bin/ ./cmd/...

test: ## Run unit tests
	go test -race ./...

lint: ## Run golangci-lint
	golangci-lint run

fmt: ## Format code
	golangci-lint fmt

scan: ## Scan the working tree and history for secrets
	gitleaks git --redact --no-banner .

hooks: ## Enable the git hooks in .githooks
	git config core.hooksPath .githooks

generate: ## Regenerate code from api/openapi.yaml
	go tool oapi-codegen -config api/oapi-codegen.yaml api/openapi.yaml

generate-check: generate ## Fail if generated code is stale (CI drift check)
	git diff --exit-code -- internal/api
	@test -z "$$(git ls-files --others --exclude-standard -- internal/api)" || (echo "untracked generated files"; exit 1)

run-worker: ## Run the worker role with variables from .env
	set -a; . ./.env; set +a; go run ./cmd/worker

run-scheduler: ## Run the scheduler role with variables from .env
	set -a; . ./.env; set +a; go run ./cmd/scheduler

run: ## Run the api role with variables from the git-ignored .env
	set -a; . ./.env; set +a; go run ./cmd/api

check: lint test build ## Lint, test and build (what CI runs, minus the scan)

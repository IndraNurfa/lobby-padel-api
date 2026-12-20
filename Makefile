.DEFAULT_GOAL := help
.PHONY: help build test lint fmt scan hooks check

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

check: lint test build ## Lint, test and build (what CI runs, minus the scan)

# Skiff task runner. Developers, the Rocky VM and CI all use these same targets,
# so a green `make ci` locally means a green CI run.
#
# On Windows, run make from Git Bash (see the guard below).

SHELL := bash
.SHELLFLAGS := -eu -o pipefail -c
.DEFAULT_GOAL := help

# WHY: from PowerShell, GNU Make on Windows can't find bash and silently falls back to
# cmd.exe, so every POSIX recipe fails with a confusing error. Fail early and clearly instead.
# (When the fallback happens, make leaves SHELL as the bare name "sh.exe".)
ifeq ($(OS),Windows_NT)
ifeq ($(SHELL),sh.exe)
$(error No POSIX shell found. On Windows, run make from Git Bash)
endif
endif

GO       ?= go
PKGS     := ./...
COVERAGE := coverage.out

.PHONY: help
help: ## List available targets
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "  %-18s %s\n", $$1, $$2}'

.PHONY: fmt
fmt: ## Format all Go code in place
	gofmt -w .

.PHONY: fmt-check
fmt-check: ## Fail if any Go file is not gofmt-formatted
	@out="$$(gofmt -l .)"; \
	if [ -n "$$out" ]; then echo "Not formatted (run 'make fmt'):"; echo "$$out"; exit 1; fi

.PHONY: vet
vet: ## Run go vet
	$(GO) vet $(PKGS)

.PHONY: lint
lint: ## Run golangci-lint if installed (CI always runs it)
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; \
	else echo "golangci-lint not installed; skipping (CI runs it)."; fi

.PHONY: test
test: ## Unit tests with the race detector
	$(GO) test -race -count=1 $(PKGS)

.PHONY: test-integration
test-integration: ## Integration tests (need Docker; agent tests run on Rocky Linux)
	$(GO) test -race -count=1 -tags integration $(PKGS)

.PHONY: cover
cover: ## Unit tests with a coverage report (coverage.html)
	$(GO) test -race -count=1 -coverprofile=$(COVERAGE) $(PKGS)
	$(GO) tool cover -html=$(COVERAGE) -o coverage.html
	@$(GO) tool cover -func=$(COVERAGE) | tail -1

.PHONY: tidy
tidy: ## Tidy go.mod and go.sum
	$(GO) mod tidy

.PHONY: ci
ci: fmt-check vet test ## Everything CI checks except lint (lint runs as its own CI job)

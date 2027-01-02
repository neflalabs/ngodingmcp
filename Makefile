.DEFAULT_GOAL := help

BINARY := ngodingmcp
PKG := ngodingmcp/internal/buildinfo

# The version comes from internal/buildinfo: <CalVer>+<commit>[.dirty].
# The commit is embedded by go build itself. The CalVer line is
#   - the exact v20* git tag on HEAD, if there is one;
#   - VERSION when given: make release VERSION=v2026.12.0;
#   - otherwise v<YYYY.MM.tHH:MM>-dev, worked out by buildinfo from the commit
#     time in local time, so `make build` and a plain `go build -o ngodingmcp ./cmd/ngodingmcp`
#     print the same version.
GIT_TAG := $(shell git describe --tags --match 'v20*' --exact-match 2>/dev/null)
ifeq ($(strip $(VERSION)),)
  ifneq ($(strip $(GIT_TAG)),)
    VERSION := $(GIT_TAG)
  endif
endif
BUILD_TIME := $(shell date -Iseconds)

LDFLAGS := -s -w -X $(PKG).buildTime=$(BUILD_TIME)
ifneq ($(strip $(VERSION)),)
LDFLAGS += -X $(PKG).version=$(VERSION)
endif
GOFLAGS := -trimpath

# Pinned here and in .github/workflows/ci.yml; keep both in step.
STATICCHECK_VERSION := v0.8.2

# `ngodingmcp -d` writes this unit with ExecStart="<absolute binary path>" serve.
UNIT_FILE := $(or $(XDG_CONFIG_HOME),$(HOME)/.config)/systemd/user/ngodingmcp.service

TASKDEV_CLI ?= $(or $(XDG_CONFIG_HOME),$(HOME)/.config)/ngodingmcp/skills/taskdev/scripts/taskdev_cli.py
TASKDEV_ROOT ?= TaskDev

.PHONY: help build release version restart clean changelog \
	fmt vet lint test test-race test-js check \
	deps-check deps-update \
	tools-update tools-budget \
	taskdev-validate taskdev-sync taskdev-next

help: ## Show available make targets
	@awk 'BEGIN {FS = ":.*## "}; \
		/^##@/ {printf "\n\033[1m%s\033[0m\n", substr($$0, 5)} \
		/^[a-zA-Z0-9_.-]+:.*## / {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)
	@echo ""

##@ Build & Service

build: ## Build static ./ngodingmcp binary (CGO_ENABLED=0)
	CGO_ENABLED=0 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/ngodingmcp

release: ## Cross-compile release binaries into dist/
	@mkdir -p dist
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/$(BINARY)-linux-amd64 ./cmd/ngodingmcp
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/$(BINARY)-linux-arm64 ./cmd/ngodingmcp
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/$(BINARY)-apple-amd64 ./cmd/ngodingmcp
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/$(BINARY)-apple-arm64 ./cmd/ngodingmcp
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/$(BINARY)-windows-amd64.exe ./cmd/ngodingmcp
	@ls -lh dist/

version: build ## Build and print embedded version
	./$(BINARY) version

changelog: ## Update CHANGELOG.md from v20* tags (preserves ## [Unreleased])
	go run ./scripts/changelog --update-file CHANGELOG.md

restart: ## Restart ngodingmcp.service safely via CLI hook
	./$(BINARY) restart

clean: ## Remove dist/ (keeps ./ngodingmcp if systemd service runs it)
	rm -rf dist
	@if grep -qsF 'ExecStart="$(CURDIR)/$(BINARY)"' "$(UNIT_FILE)"; then \
		echo "kept ./$(BINARY): ngodingmcp.service runs it (make build replaces it in place)"; \
	else \
		rm -f $(BINARY); echo "rm -f $(BINARY)"; \
	fi

##@ Verification & Quality

fmt: ## Format all Go files with gofmt
	gofmt -w .

vet: ## Run go vet across all packages
	go vet ./...

lint: ## Run staticcheck (pinned version matching CI)
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...

test: ## Run Go unit tests
	go test ./...

test-race: ## Run uncached Go tests with race detector (matches CI)
	go test -count=1 -race ./...

test-js: ## Syntax-check Web UI JavaScript files (requires node)
	@command -v node >/dev/null 2>&1 || { echo "node not found; skipping test-js"; exit 0; }
	@for f in internal/webui/web/*.js internal/webui/web/components/*.js; do [ -e "$$f" ] && node --check "$$f" || exit 1; done
	@echo "Web UI JS syntax OK"

check: fmt vet lint test-js test-race ## Format with gofmt, then run full checks (fmt, vet, lint, test-js, test-race)

##@ Dependencies

deps-check: ## List available Go module updates (ignores parent go.work)
	GOWORK=off go list -u -m all

deps-update: ## Upgrade compatible Go dependencies and tidy go.mod/go.sum (optional: GO_VERSION=1.27.4)
	@if [ -n "$(GO_VERSION)" ]; then \
		GOWORK=off go mod edit -go=$(GO_VERSION); \
	fi
	GOWORK=off go get -u ./...
	GOWORK=off go mod tidy

##@ MCP Tool Contract

tools-update: ## Update testdata/tools.golden.json after tool schema changes
	go test ./internal/mcpserver -run TestToolContract -args -update

tools-budget: ## Check tools/list payload size budget
	go test -v ./internal/mcpserver -run TestToolsListBudget

##@ TaskDev

taskdev-validate: ## Validate TaskDev structure and metadata
	python3 "$(TASKDEV_CLI)" validate --root "$(TASKDEV_ROOT)"

taskdev-sync: ## Sync TaskDev index files
	python3 "$(TASKDEV_CLI)" sync --root "$(TASKDEV_ROOT)"

taskdev-next: ## Show next pending TaskDev task
	python3 "$(TASKDEV_CLI)" next --root "$(TASKDEV_ROOT)"

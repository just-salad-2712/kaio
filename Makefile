# KAIO developer entry points. CI runs the same targets.
SHELL := /usr/bin/env bash -o pipefail

MODULE   := github.com/just-salad-2712/kaio
BIN_DIR  := bin
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT   ?= $(shell git rev-parse HEAD 2>/dev/null || echo unknown)
DATE     ?= $(shell git log -1 --format=%cI 2>/dev/null || echo unknown)
LDFLAGS  := -s -w \
	-X $(MODULE)/internal/buildinfo.version=$(VERSION) \
	-X $(MODULE)/internal/buildinfo.commit=$(COMMIT) \
	-X $(MODULE)/internal/buildinfo.date=$(DATE)

GOLANGCI_LINT_VERSION ?= v2.15.0
GOVULNCHECK_VERSION   ?= v1.10.0

# Tools are built with the project toolchain (go.mod `toolchain`) so they
# understand the targeted Go version.
GO_TOOLCHAIN  := $(shell go env GOVERSION)
TOOLS_DIR     := $(CURDIR)/$(BIN_DIR)/tools
GOLANGCI_LINT := $(TOOLS_DIR)/golangci-lint-$(GOLANGCI_LINT_VERSION)

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-12s %s\n", $$1, $$2}'

.PHONY: build
build: ## Build bin/kaio (reproducible, CGO disabled)
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/kaio ./cmd/kaio

# IMAGE names the kaio-server image make image builds (ADR-0018).
IMAGE ?= localhost:5001/kaio:dev

.PHONY: image
image: ## Build the kaio-server image $(IMAGE) for linux/amd64 (docker)
	rm -rf $(BIN_DIR)/image && mkdir -p $(BIN_DIR)/image
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/image/kaio ./cmd/kaio
	docker build --platform linux/amd64 -f build/Dockerfile -t $(IMAGE) $(BIN_DIR)/image

.PHONY: test
test: ## Run unit tests with the race detector
	go test -race -count=1 ./...

.PHONY: e2e
e2e: build ## Run the e2e suite against the current kube context (use a disposable kind cluster!)
	KAIO_BIN=$(CURDIR)/$(BIN_DIR)/kaio go test -tags e2e -count=1 -timeout 30m -v ./test/e2e/...

.PHONY: test-browser
test-browser: ## Run the Web UI browser tests in headless Chrome (KAIO_CHROME=<path> to pick the binary)
	go test -tags browser -count=1 -timeout 10m -run TestBrowser ./internal/server/...

.PHONY: cover
cover: ## Run tests with coverage report
	go test -race -count=1 -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

.PHONY: vet
vet: ## go vet
	go vet ./...

$(GOLANGCI_LINT):
	@mkdir -p $(TOOLS_DIR)
	GOBIN=$(TOOLS_DIR) GOTOOLCHAIN=$(GO_TOOLCHAIN) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	mv $(TOOLS_DIR)/golangci-lint $@

.PHONY: lint
lint: $(GOLANGCI_LINT) ## Run golangci-lint (pinned version, auto-installed)
	$(GOLANGCI_LINT) run ./...

.PHONY: vuln
vuln: ## Scan for known vulnerabilities (govulncheck)
	GOTOOLCHAIN=$(GO_TOOLCHAIN) go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

.PHONY: schema
schema: ## Regenerate schemas/v1alpha1/platform.json from api/v1alpha1
	go run ./hack/schemagen > schemas/v1alpha1/platform.json

.PHONY: generate
generate: schema chart-rbac ## Regenerate every checked-in generated file

.PHONY: chart-rbac
chart-rbac: ## Regenerate charts/kaio-server/templates/rbac.yaml from internal/rbac
	go run ./hack/chart-rbac > charts/kaio-server/templates/rbac.yaml

.PHONY: verify-matrix
verify-matrix: ## Verify every compat-matrix chart and image digest (network)
	go run ./hack/verify-matrix

.PHONY: pin-images
pin-images: ## Render every matrix entry and pin its images by digest (network)
	go run ./hack/pin-images -w

.PHONY: tidy-check
tidy-check: ## Fail if go.mod/go.sum are not tidy
	go mod tidy -diff

.PHONY: check
check: tidy-check vet lint test ## Everything CI runs except vuln

.PHONY: clean
clean: ## Remove build outputs
	rm -rf $(BIN_DIR) coverage.out

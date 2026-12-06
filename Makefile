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
# Release tools (ADR-0020), installed with go install (checksum-verified).
GORELEASER_VERSION    ?= v2.20.4
COSIGN_VERSION        ?= v3.1.6
SYFT_VERSION          ?= v1.57.2
HELM_VERSION          ?= v4.3.2

# Tools are built with the project toolchain (go.mod `toolchain`) so they
# understand the targeted Go version.
GO_TOOLCHAIN  := $(shell go env GOVERSION)
TOOLS_DIR     := $(CURDIR)/$(BIN_DIR)/tools
GOLANGCI_LINT := $(TOOLS_DIR)/golangci-lint-$(GOLANGCI_LINT_VERSION)
GORELEASER    := $(TOOLS_DIR)/goreleaser-$(GORELEASER_VERSION)
COSIGN        := $(TOOLS_DIR)/cosign-$(COSIGN_VERSION)
SYFT          := $(TOOLS_DIR)/syft-$(SYFT_VERSION)
HELM          := $(TOOLS_DIR)/helm-$(HELM_VERSION)
# Release tool binaries under their plain names, for goreleaser's hooks.
RELEASE_PATH  := $(TOOLS_DIR)/release

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-12s %s\n", $$1, $$2}'

.PHONY: build
build: ## Build bin/kaio (reproducible, CGO disabled)
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/kaio ./cmd/kaio

# IMAGE names the kaio-server image make image builds (ADR-0018).
IMAGE ?= localhost:5001/kaio:dev

# image-binaries builds the server binaries the image Dockerfile copies.
IMAGE_ARCHES ?= amd64
.PHONY: image-binaries
image-binaries:
	rm -rf $(BIN_DIR)/image && mkdir -p $(BIN_DIR)/image
	for arch in $(IMAGE_ARCHES); do \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/image/linux-$$arch/kaio ./cmd/kaio || exit 1; \
	done

.PHONY: image
image: image-binaries ## Build the kaio-server image $(IMAGE) for linux/amd64 (docker)
	docker build --platform linux/amd64 -f build/Dockerfile -t $(IMAGE) $(BIN_DIR)/image

# release-image builds the multi-arch image with buildx (a docker-container
# builder). RELEASE_IMAGE_OUTPUT=type=registry pushes it; the default
# writes an OCI archive. The digest lands in bin/image-metadata.json.
RELEASE_IMAGE_OUTPUT ?= type=oci,dest=$(BIN_DIR)/kaio-image.oci.tar
.PHONY: release-image
release-image: IMAGE_ARCHES = amd64 arm64
release-image: image-binaries ## Build the multi-arch kaio-server image $(IMAGE) (buildx)
	docker buildx build --platform linux/amd64,linux/arm64 -f build/Dockerfile \
		--provenance=false --sbom=false \
		--metadata-file $(BIN_DIR)/image-metadata.json \
		--output $(RELEASE_IMAGE_OUTPUT) -t $(IMAGE) $(BIN_DIR)/image

.PHONY: release-tools
release-tools: $(GORELEASER) $(COSIGN) $(SYFT) $(HELM) ## Install the pinned release tools
	@mkdir -p $(RELEASE_PATH)
	ln -sf $(GORELEASER) $(RELEASE_PATH)/goreleaser
	ln -sf $(COSIGN) $(RELEASE_PATH)/cosign
	ln -sf $(SYFT) $(RELEASE_PATH)/syft
	ln -sf $(HELM) $(RELEASE_PATH)/helm

# CHART_VERSION and CHART_IMAGE come from the release (ADR-0020).
CHART_VERSION ?= 0.0.0-snapshot
CHART_IMAGE   ?= ghcr.io/just-salad-2712/kaio@sha256:0000000000000000000000000000000000000000000000000000000000000000
.PHONY: chart-package
chart-package: $(HELM) ## Lint and package charts/kaio-server into bin/charts
	HELM=$(HELM) hack/release/package-chart.sh $(CHART_VERSION) $(CHART_IMAGE) $(BIN_DIR)/charts

.PHONY: e2e-tools
e2e-tools: $(COSIGN) $(HELM) ## Install the pinned helm and cosign the e2e suite uses
	@mkdir -p $(RELEASE_PATH)
	ln -sf $(COSIGN) $(RELEASE_PATH)/cosign
	ln -sf $(HELM) $(RELEASE_PATH)/helm

.PHONY: threat-check
threat-check: ## Release gate (spec 400 AC3): every AC the threat model cites is verified
	KAIO_RELEASE_CHECK=1 go test -count=1 -run TestThreatsVerified ./internal/doclint/

.PHONY: release-snapshot
release-snapshot: release-tools ## Dry-run the release: CLI archives, SBOMs, multi-arch image, chart (no signing, no publishing)
	PATH=$(RELEASE_PATH):$$PATH KAIO_SERVER_IMAGE=$(CHART_IMAGE) $(GORELEASER) release --snapshot --clean --skip=sign,publish
	$(MAKE) release-image IMAGE=ghcr.io/just-salad-2712/kaio:snapshot
	$(SYFT) oci-archive:$(BIN_DIR)/kaio-image.oci.tar -o spdx-json=$(BIN_DIR)/kaio-image.spdx.json
	$(MAKE) chart-package

.PHONY: test
test: ## Run unit tests with the race detector
	go test -race -count=1 ./...

.PHONY: e2e
e2e: build ## Run the e2e suite against the current kube context (use a disposable kind cluster!)
	KAIO_BIN=$(CURDIR)/$(BIN_DIR)/kaio go test -tags e2e -count=1 -timeout 45m -v ./test/e2e/...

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

$(GORELEASER):
	@mkdir -p $(TOOLS_DIR)
	GOBIN=$(TOOLS_DIR) GOTOOLCHAIN=$(GO_TOOLCHAIN) go install github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)
	mv $(TOOLS_DIR)/goreleaser $@

$(COSIGN):
	@mkdir -p $(TOOLS_DIR)
	GOBIN=$(TOOLS_DIR) GOTOOLCHAIN=$(GO_TOOLCHAIN) go install github.com/sigstore/cosign/v3/cmd/cosign@$(COSIGN_VERSION)
	mv $(TOOLS_DIR)/cosign $@

$(SYFT):
	@mkdir -p $(TOOLS_DIR)
	GOBIN=$(TOOLS_DIR) GOTOOLCHAIN=$(GO_TOOLCHAIN) go install github.com/anchore/syft/cmd/syft@$(SYFT_VERSION)
	mv $(TOOLS_DIR)/syft $@

$(HELM):
	@mkdir -p $(TOOLS_DIR)
	GOBIN=$(TOOLS_DIR) GOTOOLCHAIN=$(GO_TOOLCHAIN) go install helm.sh/helm/v4/cmd/helm@$(HELM_VERSION)
	mv $(TOOLS_DIR)/helm $@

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

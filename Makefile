SHELL         := /bin/bash
.SHELLFLAGS   := -euo pipefail -c
.DEFAULT_GOAL := help
.DELETE_ON_ERROR:
MAKEFLAGS     += --warn-undefined-variables --no-print-directory

VERSION ?= $(shell git describe --tags --exact-match 2>/dev/null | sed s/^v// || echo dev)
KIND    ?= unevict
BIN     := $(CURDIR)/bin/unevict
LDFLAGS := -s -w -X github.com/quenchworks/unevict/src/internal/cli.Version=$(VERSION)
GO      := CGO_ENABLED=0 go

##@ Develop

.PHONY: build
build: ## Build bin/unevict
	@$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./src/cmd/unevict
	@echo "built $(BIN) ($(VERSION))"

.PHONY: test
test: ## Run unit tests
	@$(GO) test ./...

.PHONY: lint
lint: ## gofmt check and go vet
	@out=$$(gofmt -l src); [[ -z "$$out" ]] || { echo "gofmt needed:"; echo "$$out"; exit 1; }
	@$(GO) vet ./...

.PHONY: tidy
tidy: ## go mod tidy
	@$(GO) mod tidy

.PHONY: vuln
vuln: ## Scan the module for known CVEs (trivy, comprehensive)
	@trivy fs --scanners vuln --detection-priority comprehensive --exit-code 1 .

.PHONY: chart-lint
chart-lint: ## helm lint the chart (fetches quench-common)
	@helm dependency build charts/unevict >/dev/null
	@helm lint charts/unevict -f charts/unevict/ci/e2e-values.yaml

.PHONY: check
check: lint test vuln chart-lint ## Everything CI runs

##@ Cluster

.PHONY: e2e
e2e: build ## kind end-to-end: the kubelet evicts the example pods, unevict top must name each check
	@KIND_CLUSTER=$(KIND) hack/e2e.sh

.PHONY: kind-down
kind-down: ## Delete the kind cluster
	@kind delete cluster --name $(KIND)

##@ Release

.PHONY: next-version
next-version: ## Print the next release version (MAJOR.MINOR.YYYYMMDDNN)
	@hack/next-version.sh

.PHONY: clean
clean: ## Remove bin/
	@rm -rf $(CURDIR)/bin

##@ Help

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"} /^##@/ {printf "\n%s\n", substr($$0, 5)} /^[a-zA-Z0-9_-]+:.*##/ {printf "  \033[36m%-10s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

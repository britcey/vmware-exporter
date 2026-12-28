BINARY  := vmware-exporter
VERSION := $(shell cat VERSION)

# Build information, overridable for builds without a git checkout.
REVISION   ?= $(shell git describe --always --exclude='*' --dirty=-modified 2>/dev/null)
BRANCH     ?= $(shell git rev-parse --abbrev-ref HEAD 2>/dev/null)
BUILD_USER ?= $(shell whoami)@$(shell hostname)
BUILD_DATE ?= $(shell date -u +%Y%m%d-%H:%M:%S)

VERSION_PKG := github.com/prometheus/common/version
LDFLAGS      = -s -w \
	-X $(VERSION_PKG).Version=$(VERSION) \
	-X $(VERSION_PKG).Revision=$(REVISION) \
	-X $(VERSION_PKG).Branch=$(BRANCH) \
	-X $(VERSION_PKG).BuildUser=$(BUILD_USER) \
	-X $(VERSION_PKG).BuildDate=$(BUILD_DATE)

IMAGE  ?= ghcr.io/britcey/vmware-exporter
TAG    ?= v$(VERSION)
CONFIG ?= vmware.yml
ARGS   ?=

GOLANGCI_LINT_VERSION ?= v2.16.0
GOLANGCI_LINT         := bin/golangci-lint-$(GOLANGCI_LINT_VERSION)

.DEFAULT_GOAL := help
.PHONY: help all build test cover lint fmt tidy run check-config docker clean

help: ## Show this help
	@awk -F':.*## ' '/^[a-z-]+:.*## /{printf "  %-14s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

all: lint test build ## Lint, test and build

build: ## Build bin/vmware-exporter
	CGO_ENABLED=0 go build -trimpath -tags netgo -ldflags "$(LDFLAGS)" -o bin/$(BINARY) .

test: ## Run the tests with the race detector
	go test -race ./...

cover: ## Run the tests and report coverage
	@mkdir -p bin
	go test -coverprofile=bin/coverage.out ./...
	go tool cover -func=bin/coverage.out

lint: $(GOLANGCI_LINT) ## Run golangci-lint
	$(GOLANGCI_LINT) run

$(GOLANGCI_LINT):
	GOBIN=$(CURDIR)/bin go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	mv bin/golangci-lint $@

fmt: ## Format the code
	go fmt ./...

tidy: ## Tidy go.mod and go.sum
	go mod tidy

run: build ## Run the exporter (CONFIG=vmware.yml ARGS=--log.level=debug)
	bin/$(BINARY) --config.file=$(CONFIG) $(ARGS)

check-config: build ## Validate a configuration file (CONFIG=vmware.yml)
	bin/$(BINARY) --config.file=$(CONFIG) --config.check

docker: ## Build the container image (IMAGE=... TAG=...)
	docker build \
		--build-arg REVISION="$(REVISION)" --build-arg BRANCH="$(BRANCH)" \
		--build-arg BUILD_USER="$(BUILD_USER)" --build-arg BUILD_DATE="$(BUILD_DATE)" \
		-t $(IMAGE):$(TAG) .

clean: ## Remove build output
	rm -rf bin

# kube-doctor Makefile. Run `make help` for targets.

BINARY   := kube-doctor
PLUGIN   := kubectl-doctor
PKG      := github.com/GavinDPinto/kube-doctor
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT   ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE     ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS  := -s -w \
	-X $(PKG)/internal/cli.Version=$(VERSION) \
	-X $(PKG)/internal/cli.Commit=$(COMMIT) \
	-X $(PKG)/internal/cli.Date=$(DATE)
BIN_DIR  := bin

STATICCHECK_VERSION := 2025.1.1
GORELEASER_VERSION  := v2.12.7

.DEFAULT_GOAL := build

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z_-]+:.*##/ {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

.PHONY: build
build: ## Build bin/kube-doctor and bin/kubectl-doctor
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(BINARY) ./cmd/kube-doctor
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(PLUGIN) ./cmd/kubectl-doctor

.PHONY: install
install: ## Install kube-doctor into GOBIN
	go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/kube-doctor

.PHONY: install-plugin
install-plugin: ## Install kubectl-doctor into GOBIN so `kubectl doctor` works (GOBIN must be on PATH)
	go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/kubectl-doctor

.PHONY: test
test: ## Run all tests
	go test ./...

.PHONY: test-race
test-race: ## Run tests with the race detector and coverage
	go test -race -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

.PHONY: fmt
fmt: ## Format the code
	gofmt -s -w .

.PHONY: lint
lint: ## gofmt check, go vet and staticcheck
	@test -z "$$(gofmt -s -l . | tee /dev/stderr)" || (echo "run 'make fmt'"; exit 1)
	go vet ./...
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...

.PHONY: fixtures
fixtures: ## Regenerate the JSON fixtures in testdata/scenarios and examples/
	go run ./hack/genfixtures

.PHONY: golden
golden: ## Regenerate golden outputs (testdata/golden) after an intentional output change
	go test ./internal/cli -update

.PHONY: demo
demo: build ## Scan the example dump
	KUBE_DOCTOR_NOW=2026-11-05T10:00:00Z $(BIN_DIR)/$(BINARY) scan --from-file examples/cluster-dump.json

.PHONY: dump
dump: ## Write the current cluster's state to dump.json for offline use
	kubectl get pods,events,deploy,rs,nodes,pvc -A -o json > dump.json

.PHONY: snapshot
snapshot: ## Build release archives locally with GoReleaser (no publish)
	go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION) release --snapshot --clean

.PHONY: release-check
release-check: ## Validate .goreleaser.yaml
	go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION) check

.PHONY: krew-manifest
krew-manifest: ## Render the Krew manifest for TAG from dist/checksums.txt
	@test -n "$(TAG)" || (echo "usage: make krew-manifest TAG=v0.1.0"; exit 1)
	go run ./hack/krewmanifest -tag $(TAG) -checksums dist/checksums.txt > dist/doctor.yaml
	@echo "wrote dist/doctor.yaml"

.PHONY: clean
clean: ## Remove build output
	rm -rf $(BIN_DIR) dist coverage.out

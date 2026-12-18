# Root Makefile: build, vet, and test the whole Go workspace.
#
#   make            full Go check: build -> vet -> test (fails on the first error)
#   make full       everything: the Go check above, then the web build (tsc + vite)
#   make web        web only: npm install if needed, type-check, bundle into web/dist
#   make dev        run locally: Go API :8080 + vite :5173 with hot reload (./dev.sh split)
#   make dev-unified  run locally: build UI, one Go process serves API + UI on :8080 (./dev.sh unified)
#   make build      compile every package
#   make vet        run go vet
#   make test       run all tests with per-package coverage
#   make coverage   true per-file coverage of the shared logic (merged, incl. go func total)
#   make artifacts  cross-compile deployment binaries (all lambdas + server) into bin/
#   make clean      remove bin/ and coverage.out

MODULES = ./shared/... ./aws/... ./server/...

BINS_DIR = bin
GOOS ?= linux
GOARCH ?= amd64

# Every aws/.../main.go is a deployable lambda.
LAMBDA_DIRS := $(shell find aws -name main.go -exec dirname {} \;)

.PHONY: all full web dev dev-unified build vet test coverage artifacts clean

# Like `mvn clean install`: stops at the first build, vet, or test failure.
all: build vet test

# Backend + frontend. `all` stays Go-only: build.sh and CI use it for the backend half.
full: all web

web:
	./build.sh web

# Local dev runners (not for production; see deploy/README.md). Ctrl+C stops everything.
dev:
	./dev.sh split

dev-unified:
	./dev.sh unified

build:
	go build $(MODULES)

vet:
	go vet $(MODULES)

test:
	# Run the shared test suite and write coverage.out (consumed by CI), scoped to
	# the shared business logic. The aws/ and server/ packages are thin untested
	# adapters, compile-checked by build/vet/artifacts. See `make coverage` for the
	# merged per-file union.
	go test -coverprofile=coverage.out ./shared/...
	@go tool cover -func=coverage.out | tail -n 1

# True per-file coverage of the shared logic, merged across all tests
# (go tool cover correctly unions the -coverpkg profile; raw summing does not).
coverage:
	@go test -coverpkg=github.com/lnk.by/shared/... -coverprofile=coverage.out $(MODULES) >/dev/null 2>&1
	@go tool cover -func=coverage.out

artifacts:
	mkdir -p $(BINS_DIR)
	@for dir in $(LAMBDA_DIRS); do \
		out=$$(echo $$dir | sed 's|/|_|g'); \
		echo "Building $$dir -> $(BINS_DIR)/$$out"; \
		GOOS=$(GOOS) GOARCH=$(GOARCH) go build -o $(BINS_DIR)/$$out ./$$dir || exit 1; \
	done
	GOOS=$(GOOS) GOARCH=$(GOARCH) go build -o $(BINS_DIR)/server ./server

clean:
	rm -rf $(BINS_DIR) coverage.out

# Root Makefile: build, vet, and test the whole Go workspace.
#
#   make            full check: build -> vet -> test (fails on the first error)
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

.PHONY: all build vet test coverage artifacts clean

# Like `mvn clean install`: stops at the first build, vet, or test failure.
all: build vet test

build:
	go build $(MODULES)

vet:
	go vet $(MODULES)

test:
	# Per-package coverage: each number is that package's own code (the readable,
	# honest view). crud.go's own number looks low because it is exercised by the
	# entity tests in other packages; see `make coverage` for true per-file numbers.
	go test -cover $(MODULES)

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

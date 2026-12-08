# Root Makefile: build, vet, and test the whole Go workspace.
#
#   make            full check: build -> vet -> test (fails on the first error)
#   make build      compile every package
#   make vet        run go vet
#   make test       run all tests with a coverage summary
#   make artifacts  cross-compile deployment binaries (all lambdas + server) into bin/
#   make clean      remove bin/ and coverage.out

MODULES = ./shared/... ./aws/... ./server/...

BINS_DIR = bin
GOOS ?= linux
GOARCH ?= amd64

# Every aws/.../main.go is a deployable lambda.
LAMBDA_DIRS := $(shell find aws -name main.go -exec dirname {} \;)

.PHONY: all build vet test artifacts clean

# Like `mvn clean install`: stops at the first build, vet, or test failure.
all: build vet test

build:
	go build $(MODULES)

vet:
	go vet $(MODULES)

test:
	# -coverpkg credits cross-package coverage (e.g. the entity tests exercising
	# the generic crud.go), so the number reflects true union coverage of the
	# shared business logic rather than each package's own tests only.
	go test -coverpkg=github.com/lnk.by/shared/... -coverprofile=coverage.out $(MODULES)
	@go tool cover -func=coverage.out | tail -n 1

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

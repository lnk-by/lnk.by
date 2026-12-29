# Root Makefile: build, vet, and test the Go workspace and the web UI.
#
#   make help          list these targets
#   make / make all    everything: backend, then web (fails on the first error)
#   make backend       Go only: build -> vet -> test
#   make web           web only: npm install if needed, type-check, bundle into web/dist, unit tests
#   make run_split     run locally: Go API :8080 + vite :5173 with hot reload (./dev.sh split)
#   make run_unified   run locally: build UI, one Go process serves API + UI on :8080 (./dev.sh unified)
#   make stop          stop what run_split / run_unified started, e.g. from another terminal (./dev.sh stop)
#   make db_migrate    apply pending shared/db/migrations to the local DB from server/.env (./db-migrate.sh)
#   make db_status     list applied and pending migrations of the local DB
#   make db_baseline   once per existing DB: record migrations up to UPTO=00NN as applied without running them
#   make lint          golangci-lint per module, as the CI lint job runs it
#   make ci            what GitHub runs: lint, tests + coverage minimums (uncached), artifacts, web + local-state warnings
#   make e2e           browser tests (headless Chromium, Playwright) against the real server; slow, not in ci
#   make e2e_report    open the last browser-test report (serves it at http://localhost:9323; Ctrl+C stops)
#   make build         compile every package
#   make vet           run go vet
#   make test          run all Go tests (shared with coverage, then aws + server)
#   make coverage      both coverage reports below: Go, then web
#   make coverage_go   true per-file coverage of the shared logic (merged, incl. go func total)
#   make coverage_web  per-file coverage of the web app (vitest + v8; ~1 min, reruns the web tests)
#   make artifacts     cross-compile deployment binaries (all lambdas + server) into bin/;
#                      GEO=city|country also bundles DB-IP Lite into bin/geoip/ (default GEO=none)
#   make geoip         download/update the GeoIP database for the local server into server/ (scripts/geoip-download.sh)
#   make extension     check the browser extension's messages and pack it into bin/lnkby-extension.zip
#   make clean         remove bin/, coverage.out and web/coverage

MODULES = ./shared/... ./aws/... ./server/...

BINS_DIR = bin
GOOS ?= linux
GOARCH ?= amd64

# Every aws/.../main.go is a deployable lambda.
LAMBDA_DIRS := $(shell find aws -name main.go -exec dirname {} \;)

.PHONY: help all backend web lint ci e2e e2e_report run_split run_unified stop db_migrate db_status db_baseline build vet test coverage coverage_go coverage_web artifacts geoip extension clean

# Like `mvn clean install`: stops at the first build, vet, test, or web build failure.
all: backend web

backend: build vet test

web:
	./build.sh web

# golangci-lint: same version as the CI lint job (.github/workflows/build.yml), keep them in sync.
# Found on PATH or in $(go env GOPATH)/bin; override with GOLANGCI_LINT=/path/to/golangci-lint.
GOLANGCI_LINT_VERSION = 2.15.0
GOLANGCI_LINT ?= $(shell command -v golangci-lint 2>/dev/null || echo $$(go env GOPATH)/bin/golangci-lint)
LINT_MODULES = shared aws server

lint:
	@[ -x "$(GOLANGCI_LINT)" ] || { echo "golangci-lint not found. Install the CI version:"; \
		echo "  go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$(GOLANGCI_LINT_VERSION)"; exit 1; }
	@v=$$($(GOLANGCI_LINT) version 2>&1 | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1); \
		[ "$$v" = "$(GOLANGCI_LINT_VERSION)" ] || echo "WARNING: golangci-lint $$v here, CI uses $(GOLANGCI_LINT_VERSION)"
	@for m in $(LINT_MODULES); do echo "==> lint $$m"; (cd $$m && $(GOLANGCI_LINT) run ./...) || exit 1; done

# Everything the GitHub checks run (build.yml: test, artifacts, lint; web.yml: web build), so a
# green `make ci` should mean green CI. Differences it can't remove are printed as warnings:
# files CI won't see (uncommitted/untracked) and a Node version other than CI's.
CI_NODE_MAJOR = 24

ci:
	@if [ -n "$$(git status --porcelain)" ]; then \
		echo "WARNING: uncommitted/untracked files. CI builds only what is committed and pushed:"; \
		git status --short | sed 's/^/    /'; fi
	@n=$$(node -v 2>/dev/null | sed -E 's/^v([0-9]+).*/\1/'); [ "$$n" = "$(CI_NODE_MAJOR)" ] || \
		echo "WARNING: Node $${n:-missing} here, CI's web build uses Node $(CI_NODE_MAJOR)"
	$(MAKE) lint
	GOFLAGS=-count=1 $(MAKE) coverage_go
	$(MAKE) artifacts
	WEB_COVERAGE=1 $(MAKE) web
	@echo "==> make ci: passed"

# Browser (end-to-end) tests: build the web app, the server and the launcher (shared/test/e2eserver,
# which runs both on a throwaway embedded Postgres), then run Playwright in headless Chromium. Minutes,
# not seconds, so it is its own target and its own GitHub workflow (e2e.yml), not part of `make ci`.
# Pass Playwright arguments in E2E_ARGS, e.g. make e2e E2E_ARGS="e2e/links.spec.ts --headed".
# Report: web/playwright-report (npx playwright show-report). See web/e2e/README.md.
E2E_ARGS ?=

e2e:
	cd web && { [ -d node_modules ] || npm ci; } && npm run build
	go build -o $(BINS_DIR)/server ./server
	go build -o $(BINS_DIR)/e2eserver ./shared/test/e2eserver
	cd web && npx playwright install chromium
	cd web && npx playwright test $(E2E_ARGS)

e2e_report:
	cd web && npx playwright show-report

# Prints the target list from the comment block at the top of this file.
help:
	@sed -n 's/^#   //p' $(firstword $(MAKEFILE_LIST))

# Local dev runners (not for production; see deploy/README.md). Ctrl+C stops everything.
run_split:
	./dev.sh split

run_unified:
	./dev.sh unified

stop:
	./dev.sh stop

# Local DB migrations (not for production). Applied files are recorded in schema_migration; a
# database that predates it needs `make db_baseline UPTO=<last migration it has>` once.
db_migrate:
	./db-migrate.sh up

db_status:
	./db-migrate.sh status

db_baseline:
	./db-migrate.sh baseline $(UPTO)

build:
	go build $(MODULES)

vet:
	go vet $(MODULES)

test:
	# Run the shared test suite and write coverage.out (consumed by CI), scoped to
	# the shared business logic, then the aws/ and server/ adapter tests (lambda
	# handlers, workers), which have no coverage target of their own. See
	# `make coverage` for the merged per-file union.
	go test -coverprofile=coverage.out ./shared/...
	@go tool cover -func=coverage.out | tail -n 1
	go test ./aws/... ./server/...

coverage: coverage_go coverage_web

# True per-file coverage of the shared logic, merged across all tests
# (go tool cover correctly unions the -coverpkg profile; raw summing does not). Runs every Go test; on a
# failure it prints the failing tests' output (a green run stays quiet). Fails below COVERAGE_GO_MIN (%),
# set a little under the current total: raise it as coverage grows. CI runs this (build.yml).
COVERAGE_GO_MIN ?= 84

coverage_go:
	@log=$$(mktemp); \
	if ! go test -coverpkg=github.com/lnk.by/shared/... -coverprofile=coverage.out $(MODULES) >$$log 2>&1; then \
		grep -vE '^(ok|\?) ' $$log | grep -vE 'coverage: [0-9.]+% of statements' | tail -n 300; \
		rm -f $$log; echo "coverage_go: tests failed (output above)"; exit 1; \
	fi; rm -f $$log
	@go tool cover -func=coverage.out
	@total=$$(go tool cover -func=coverage.out | awk '/^total:/ {sub("%","",$$NF); print $$NF}'); \
	if awk -v t="$$total" -v m="$(COVERAGE_GO_MIN)" 'BEGIN {exit !(t < m)}'; then \
		echo "coverage_go: total $$total% is below the minimum $(COVERAGE_GO_MIN)%"; exit 1; \
	fi; echo "coverage_go: total $$total% (minimum $(COVERAGE_GO_MIN)%)"

# Web coverage: the unit tests (vitest) with v8 coverage, a per-file table and a summary; fails below the
# minimums in web/vitest.config.ts (coverage.thresholds). Output also in web/coverage/. CI runs it in the web
# build instead of the plain unit tests (WEB_COVERAGE=1 ./build.sh web, see web.yml).
coverage_web:
	cd web && { [ -d node_modules ] || npm ci; } && npm run test:coverage

artifacts:
	mkdir -p $(BINS_DIR)
	@for dir in $(LAMBDA_DIRS); do \
		out=$$(echo $$dir | sed 's|/|_|g'); \
		echo "Building $$dir -> $(BINS_DIR)/$$out"; \
		GOOS=$(GOOS) GOARCH=$(GOARCH) go build -o $(BINS_DIR)/$$out ./$$dir || exit 1; \
	done
	GOOS=$(GOOS) GOARCH=$(GOARCH) go build -o $(BINS_DIR)/server ./server
	@case "$(GEO)" in \
		none) echo "No GeoIP database bundled (GEO=none): install one with scripts/geoip-download.sh (docs/SETUP.md)";; \
		city|country) scripts/geoip-download.sh --source dbip --edition $(GEO) --dir $(BINS_DIR)/geoip;; \
		*) echo "GEO must be none, city or country"; exit 1;; \
	esac

# The GeoIP database of the server distribution (docs/SETUP.md, "GeoIP database"). Only DB-IP Lite (CC BY 4.0)
# may be bundled: MaxMind GeoLite2 is not redistributable, so a distribution ships the download script and the
# operator fetches GeoLite2 with their own MAXMIND_LICENSE_KEY.
GEO ?= none

# Local dev: the database the server in server/ reads. MaxMind when MAXMIND_LICENSE_KEY is set, else DB-IP Lite;
# GEOIP_EDITION=country for the small one. The running server picks up a new file within GEOIP_RELOAD (5m).
GEOIP_EDITION ?= city
geoip:
	scripts/geoip-download.sh --edition $(GEOIP_EDITION) --dir server

extension:
	node extension/check-messages.mjs
	mkdir -p $(BINS_DIR)
	rm -f $(BINS_DIR)/lnkby-extension.zip
	cd extension && zip -qr ../$(BINS_DIR)/lnkby-extension.zip . -x 'README.md' -x 'check-messages.mjs'
	@echo "$(BINS_DIR)/lnkby-extension.zip: upload it in the Chrome Web Store developer dashboard"

clean:
	rm -rf $(BINS_DIR) coverage.out web/coverage

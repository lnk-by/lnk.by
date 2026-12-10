#!/usr/bin/env bash
#
# Build and verify the whole project: the Go backend (via make) and the web frontend
# (via npm). This is a convenience wrapper so you — and CI — have one entry point;
# backend-only work can still run `make` directly without Node installed.
#
# Usage:
#   ./build.sh            # everything (backend + web)
#   ./build.sh backend    # Go only (build + vet + test)  — same as `make all`
#   ./build.sh web        # web only (install + type-check + bundle)
#
# Requires: the Go toolchain (backend) and Node/npm (web).

set -euo pipefail
cd "$(dirname "$0")"

target="${1:-all}"

build_backend() {
  echo "==> backend: make all"
  make all
}

build_web() {
  if [ ! -f web/package.json ]; then
    echo "==> web: no web/package.json — skipping (frontend not present on this branch)"
    return 0
  fi
  echo "==> web: npm install + build (tsc + vite)"
  (
    cd web
    # npm ci is faster/reproducible once a lockfile is committed; fall back to install.
    if [ -f package-lock.json ]; then
      npm ci
    else
      npm install
    fi
    npm run build
  )
}

case "$target" in
  backend) build_backend ;;
  web)     build_web ;;
  all)     build_backend; build_web ;;
  *)
    echo "usage: $0 [all|backend|web]" >&2
    exit 2
    ;;
esac

echo "==> build.sh: done ($target)"

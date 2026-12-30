#!/usr/bin/env bash
#
# Build and verify the project: the Go backend (via make) and the web frontend (via npm).
# One entry point for you and CI; backend-only work can still run `make` directly.
#
# Usage:
#   ./build.sh            # auto: detect which half changed (git) and build just that
#   ./build.sh all        # both halves
#   ./build.sh backend    # Go only (build + vet + test) — same as `make backend`
#   ./build.sh web        # web only (install if needed + type-check + bundle + unit tests)
#
# Auto compares the working tree (staged/unstaged/untracked) plus this branch's commits
# against BASE_REF (default: main). Override with `BASE_REF=origin/main ./build.sh`.
#
# Requires: the Go toolchain (backend) and Node/npm (web).

set -euo pipefail
cd "$(dirname "$0")"

target="${1:-auto}"
BASE_REF="${BASE_REF:-main}"

build_backend() {
  echo "==> backend: make backend"
  make backend
}

build_web() {
  if [ ! -f web/package.json ]; then
    echo "==> web: no web/package.json — skipping (frontend not present on this branch)"
    return 0
  fi
  (
    cd web
    # Install only when deps changed — node_modules missing, or package.json / the lockfile
    # is newer than it. Saves the slowest step on repeat runs.
    if [ ! -d node_modules ] \
      || [ package.json -nt node_modules ] \
      || { [ -f package-lock.json ] && [ package-lock.json -nt node_modules ]; }; then
      echo "==> web: installing dependencies"
      if [ -f package-lock.json ]; then npm ci; else npm install; fi
    else
      echo "==> web: dependencies up to date — skipping install"
    fi
    echo "==> web: build (tsc --noEmit + vite)"
    npm run build
    # WEB_COVERAGE=1 (CI): the same tests with coverage, failing below the minimums in vitest.config.ts.
    if [ "${WEB_COVERAGE:-}" = 1 ]; then
      echo "==> web: unit tests with coverage (vitest)"
      npm run test:coverage
    else
      echo "==> web: unit tests (vitest)"
      npm test
    fi
  )
}

# All files touched on this branch: working-tree changes + commits since the base.
detect_changes() {
  {
    git diff --name-only 2>/dev/null || true
    git diff --name-only --cached 2>/dev/null || true
    git ls-files --others --exclude-standard 2>/dev/null || true
    base=$(git merge-base "$BASE_REF" HEAD 2>/dev/null || true)
    [ -n "$base" ] && git diff --name-only "$base"...HEAD 2>/dev/null || true
  } | sort -u
}

run_auto() {
  local changed web_hit backend_hit
  changed="$(detect_changes)"

  if [ -z "$changed" ]; then
    echo "==> auto: no changes vs $BASE_REF — building everything"
    build_backend
    build_web
    return
  fi

  echo "==> auto: changed files:"
  echo "$changed" | sed 's/^/     /'

  web_hit=$(echo "$changed" | grep -qE '^web/' && echo 1 || true)
  backend_hit=$(echo "$changed" | grep -qE '\.go$|^(shared|aws|server)/|^go\.(work|mod|sum)|[Mm]akefile' && echo 1 || true)

  if [ -z "$web_hit" ] && [ -z "$backend_hit" ]; then
    echo "==> auto: only non-build files changed (docs / ci / scripts) — nothing to build"
    return
  fi

  [ -n "$backend_hit" ] && build_backend
  [ -n "$web_hit" ] && build_web
  return 0
}

case "$target" in
  auto)    run_auto ;;
  all)     build_backend; build_web ;;
  backend) build_backend ;;
  web)     build_web ;;
  *)
    echo "usage: $0 [auto|all|backend|web]" >&2
    exit 2
    ;;
esac

echo "==> build.sh: done ($target)"

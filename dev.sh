#!/usr/bin/env bash
#
# Run the app locally for development. NOT for production (see deploy/README.md).
#
# Usage:
#   ./dev.sh              # same as split
#   ./dev.sh split        # Go API on :8080 + vite dev server on :5173 (hot reload). Open :5173.
#   ./dev.sh unified      # build the web UI, then ONE Go process serves API + UI. Open :8080.
#
# Both modes set APP_BASE_URL themselves (it must match the origin the browser uses, for OAuth
# redirects and email links), so server/.env doesn't need editing to switch. Social login needs the
# matching callback registered with the provider: <origin>/auth/oauth/<provider>/callback.
# Everything else comes from server/.env. Ctrl+C stops everything this script started.

set -euo pipefail
cd "$(dirname "$0")"
root="$PWD"
mode="${1:-split}"
case "$mode" in
  split|unified) ;;
  *) echo "usage: $0 [split|unified]" >&2; exit 2 ;;
esac

# The server always listens on :8080; fail fast instead of a confusing bind error later.
port_busy() { (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }
if port_busy 8080; then
  echo "dev.sh: something is already listening on :8080 (another server?). Stop it first." >&2
  exit 1
fi

case "$mode" in
  split)
    if port_busy 5173; then
      echo "dev.sh: something is already listening on :5173 (another vite?). Stop it first." >&2
      exit 1
    fi
    [ -d web/node_modules ] || (cd web && npm install)

    # Run both in the background; on exit (Ctrl+C or either one dying) stop the other.
    pids=()
    cleanup() {
      trap - EXIT INT TERM
      kill "${pids[@]}" 2>/dev/null || true
      wait 2>/dev/null || true
    }
    trap cleanup EXIT INT TERM

    (cd server && APP_BASE_URL=http://localhost:5173 exec go run .) &
    pids+=($!)
    (cd web && exec npm run dev -- --strictPort) &
    pids+=($!)

    echo "==> dev.sh split: API http://localhost:8080, UI http://localhost:5173 (Ctrl+C to stop)"
    wait -n   # returns when either process exits; the trap then stops the other
    ;;

  unified)
    ./build.sh web
    cp deploy/env-config/unified.js web/dist/env-config.js
    echo "==> dev.sh unified: http://localhost:8080 (Ctrl+C to stop; rerun after UI changes)"
    cd server
    SERVE_UI="$root/web/dist" APP_BASE_URL=http://localhost:8080 exec go run .
    ;;

  *)
    echo "usage: $0 [split|unified]" >&2
    exit 2
    ;;
esac

#!/usr/bin/env bash
#
# Run the app locally for development. NOT for production (see deploy/README.md).
#
# Usage:
#   ./dev.sh              # same as split
#   ./dev.sh split        # Go API on :8080 + vite dev server on :5173 (hot reload). Open :5173.
#   ./dev.sh unified      # build the web UI, then ONE Go process serves API + UI. Open :8080.
#   ./dev.sh stop         # stop the server and vite started by either mode (e.g. from another terminal)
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
  split|unified|stop) ;;
  *) echo "usage: $0 [split|unified|stop]" >&2; exit 2 ;;
esac

# stop: end whatever this script runs on :8080 (the Go server, via `go run` or bin/server) and :5173
# (vite). A listener that isn't recognisably ours is reported, not killed. Stopping the server also
# ends its `go run`/dev.sh parent (unified execs into it; split's trap then stops vite as well).
if [ "$mode" = stop ]; then
  ours='/go-build/.*/server( |$)|/exe/server( |$)|/bin/server( |$)|/vite( |$)'
  pids=()
  for port in 8080 5173; do
    for pid in $(ss -Hltnp "sport = :$port" 2>/dev/null | sed -n 's/.*pid=\([0-9]*\).*/\1/p' | sort -u); do
      cmd=$(ps -o args= -p "$pid" 2>/dev/null || true)
      if printf '%s' "$cmd" | grep -Eq "$ours"; then
        echo "dev.sh stop: :$port pid $pid  $cmd"
        pids+=("$pid")
      else
        echo "dev.sh stop: :$port pid $pid is not ours, left running: $cmd" >&2
      fi
    done
  done
  if [ ${#pids[@]} -eq 0 ]; then
    echo "dev.sh stop: nothing of ours is running on :8080 or :5173"
    exit 0
  fi
  kill "${pids[@]}" 2>/dev/null || true
  for _ in $(seq 1 50); do   # up to 5s for a clean shutdown, then force
    alive=(); for pid in "${pids[@]}"; do kill -0 "$pid" 2>/dev/null && alive+=("$pid"); done
    [ ${#alive[@]} -eq 0 ] && { echo "dev.sh stop: stopped"; exit 0; }
    sleep 0.1
  done
  echo "dev.sh stop: still running after 5s, sending SIGKILL to ${alive[*]}" >&2
  kill -9 "${alive[@]}" 2>/dev/null || true
  exit 0
fi

# The server always listens on :8080; fail fast instead of a confusing bind error later.
port_busy() { (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }
if port_busy 8080; then
  echo "dev.sh: something is already listening on :8080 (another server?). Stop it first." >&2
  exit 1
fi

# A database behind the checkout's migrations fails in confusing ways; say so up front (never fatal).
./db-migrate.sh check || true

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
    echo "==> dev.sh unified: http://localhost:8080 (Ctrl+C to stop; rerun after UI changes)"
    cd server
    SERVE_UI="$root/web/dist" APP_BASE_URL=http://localhost:8080 exec go run .
    ;;

  *)
    echo "usage: $0 [split|unified]" >&2
    exit 2
    ;;
esac

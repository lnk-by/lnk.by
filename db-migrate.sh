#!/usr/bin/env bash
#
# Apply shared/db/migrations/*.sql to the local database (DB_URL/DB_USER/DB_PASSWORD from server/.env,
# or from the environment if already set). NOT for production.
#
# Usage:
#   ./db-migrate.sh            # same as up
#   ./db-migrate.sh up         # apply every migration not applied yet, in file-name order
#   ./db-migrate.sh status     # list applied and pending migrations, change nothing
#   ./db-migrate.sh check      # print a warning if migrations are pending, change nothing (dev.sh)
#   ./db-migrate.sh baseline [UPTO]
#                              # one-time, for a database that predates this script: record the
#                              # migrations up to and including UPTO (e.g. 0050) as applied without
#                              # running them; without UPTO, all of them (a fresh database made from
#                              # create.sql already has everything)
#
# Applied migrations are recorded by file name in the table schema_migration, so a migration that only
# exists on a feature branch (say 0051 while 0055 is applied) still runs when that branch is checked out.
# Each file runs in its own psql session, stopping at the first error; it is recorded only if it
# succeeds. Migrations bring their own BEGIN/COMMIT.
#
# Before the first `up`, the database must have a baseline: the older migrations (0005-0031) are not
# safe to run twice, so `up` refuses to guess which ones a database already has.

set -euo pipefail
cd "$(dirname "$0")"
cmd="${1:-up}"
dir=shared/db/migrations

if [ -z "${DB_URL:-}" ] && [ -f server/.env ]; then
  set -a; . server/.env; set +a
fi
[ -n "${DB_URL:-}" ] || { echo "db-migrate: DB_URL is not set (server/.env or the environment)" >&2; exit 2; }
# DB_URL may carry the credentials itself; DB_USER/DB_PASSWORD fill in what it doesn't.
[ -n "${DB_USER:-}" ] && export PGUSER="$DB_USER"
[ -n "${DB_PASSWORD:-}" ] && export PGPASSWORD="$DB_PASSWORD"

psql_q() { psql "$DB_URL" -X -q -v ON_ERROR_STOP=1 "$@"; }
# the target, without credentials, for the messages
where=$(psql_q -Atc "SELECT current_database() || ' on ' || coalesce(host(inet_server_addr()), 'local socket') || ':' || current_setting('port')")

has_table() { [ "$(psql_q -Atc "SELECT to_regclass('schema_migration') IS NOT NULL")" = t ]; }
ensure_table() {
  psql_q -c "CREATE TABLE IF NOT EXISTS schema_migration (
    version    TEXT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    baseline   BOOLEAN NOT NULL DEFAULT false)"
}

files=()
for f in "$dir"/[0-9]*.sql; do
  name=$(basename "$f" .sql)
  [[ "$name" =~ ^[0-9]{4}_[a-z0-9_]+$ ]] || { echo "db-migrate: unexpected file name $f" >&2; exit 2; }
  files+=("$name")
done

applied=" "
if has_table; then
  applied=" $(psql_q -Atc "SELECT version FROM schema_migration" | tr '\n' ' ')"
fi
pending=()
for n in "${files[@]}"; do
  [[ "$applied" == *" $n "* ]] || pending+=("$n")
done

case "$cmd" in
  status)
    echo "db-migrate: $where"
    if ! has_table; then
      echo "  no baseline yet: run ./db-migrate.sh baseline <last migration this database has>"
      exit 0
    fi
    echo "  applied: $(echo "$applied" | wc -w)"
    if [ ${#pending[@]} -eq 0 ]; then echo "  pending: none"; else printf '  pending: %s\n' "${pending[@]}"; fi
    # recorded but no longer on disk: usually a migration from another branch
    for n in $applied; do
      [ -f "$dir/$n.sql" ] || echo "  applied, not in this checkout: $n"
    done
    ;;

  check)
    if ! has_table; then
      echo "WARNING: $where has no migration baseline; see ./db-migrate.sh (make db_baseline)" >&2
    elif [ ${#pending[@]} -gt 0 ]; then
      echo "WARNING: $where misses migration(s): ${pending[*]}. Run: make db_migrate" >&2
    fi
    ;;

  baseline)
    upto="${2:-}"
    if [ -n "$upto" ] && ! [[ "$upto" =~ ^[0-9]{4}$ ]]; then
      echo "db-migrate: UPTO is a migration number, like 0050" >&2; exit 2
    fi
    if has_table && [ "$(psql_q -Atc "SELECT count(*) FROM schema_migration")" != 0 ]; then
      echo "db-migrate: $where already has a baseline; see ./db-migrate.sh status" >&2; exit 1
    fi
    ensure_table
    n_marked=0
    for n in "${files[@]}"; do
      if [ -z "$upto" ] || [[ "${n:0:4}" < "$upto" || "${n:0:4}" == "$upto" ]]; then
        psql_q -c "INSERT INTO schema_migration (version, baseline) VALUES ('$n', true) ON CONFLICT DO NOTHING"
        n_marked=$((n_marked + 1))
      fi
    done
    echo "db-migrate: $where: $n_marked migrations recorded as applied${upto:+ (up to $upto)}, none run"
    "$0" status
    ;;

  up)
    if ! has_table; then
      echo "db-migrate: $where has no baseline yet. Record what it already has, once:" >&2
      echo "  make db_baseline UPTO=<last migration applied by hand, e.g. 0050>" >&2
      echo "  (a database made from create.sql: make db_baseline, with no UPTO)" >&2
      exit 1
    fi
    if [ ${#pending[@]} -eq 0 ]; then echo "db-migrate: $where is up to date"; exit 0; fi
    for n in "${pending[@]}"; do
      echo "==> $n"
      # one session: the file, then its record, so a failed file is never recorded
      psql_q -f "$dir/$n.sql" -c "INSERT INTO schema_migration (version) VALUES ('$n') ON CONFLICT DO NOTHING"
    done
    echo "db-migrate: $where: applied ${#pending[@]} migration(s)"
    ;;

  *) echo "usage: $0 [up|status|check|baseline [UPTO]]" >&2; exit 2 ;;
esac

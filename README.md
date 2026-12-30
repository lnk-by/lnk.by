# lnk.by

Multi-cloud URL tracking system in Go.

The code is a Go workspace (`go.work`) with several modules: `shared` (business
logic), `aws` (Lambda handlers), and `server` (a standalone HTTP server that runs
the same logic). Build and test commands operate across all of them.

## Prerequisites

- **Go 1.27 or newer** (the module `go` directive pins `1.27.5`; the toolchain
  fetches it automatically).
- Nothing else is required to build or test. The integration tests start their own
  throwaway PostgreSQL via [`embedded-postgres`](https://github.com/fergusstrange/embedded-postgres),
  so no database setup is needed.

## Build and test

A `makefile` wraps the common tasks. The default target builds and checks
everything and **stops at the first failure**:

```sh
make            # = make all: backend, then web (like `mvn clean install`)
make backend    # Go only: build -> vet -> test
make web        # web UI only: npm install if needed, type-check, bundle into web/dist
make clean all  # same as make, but clean bin/ and coverage.out first
make help       # list all targets
```

Individual targets:

```sh
make build      # compile every package
make vet        # go vet across all modules
make test       # run all tests and print a coverage summary
make coverage   # per-file coverage reports: Go (coverage_go), then web (coverage_web)
make e2e        # browser tests: headless Chromium against the real server (slow; web/e2e/README.md)
make artifacts  # cross-compile deployment binaries (all lambdas + server) into bin/
make clean      # remove bin/ and coverage.out
```

The equivalent plain `go` commands (useful in CI or without `make`):

```sh
go build ./shared/... ./aws/... ./server/...
go vet   ./shared/... ./aws/... ./server/...
go test  ./shared/... ./aws/... ./server/...
```

> This is a multi-module workspace, so a bare `go test ./...` from the repo root
> only sees the root module — list the module paths as shown above.

Useful test flags: `-count=1` (bypass the cache), `-v` (verbose), `-cover`.

## Running the server locally

The standalone server reads its configuration from `server/.env` and serves on
`:8080`. It needs a reachable PostgreSQL (set `DB_URL`, `DB_USER`, `DB_PASSWORD`),
and must be started from the `server/` directory so it finds `./.env` and the
static assets it serves via relative paths.

```sh
cd server && go run .
```

### Running with the web UI

Shortcuts (dev only, Ctrl+C stops everything):

```sh
make run_split     # 2 processes: Go API :8080 + vite :5173 (hot reload), open :5173
make run_unified   # 1 process: build UI, Go server serves API + UI on :8080, open :8080
```

The script sets `APP_BASE_URL` for each mode, so you don't need to edit `.env` to switch. What it
runs is spelled out below.

**Dev (hot reload):** two processes. Vite on `:5173` proxies the API to the server.

```sh
cd server && go run .        # API on :8080 (.env: APP_BASE_URL=http://localhost:5173)
cd web && npm run dev        # open http://localhost:5173
```

**Unified (one process):** the server also serves the built UI.

```sh
cd web && npm run build
cd ../server && SERVE_UI=../web/dist APP_BASE_URL=http://localhost:8080 go run .
# open http://localhost:8080
```

- Variables on the command line override `.env`.
- For social login in this mode, register `http://localhost:8080/auth/oauth/<provider>/callback`
  with the provider.
- There's no hot reload: run `npm run build` again after UI changes.

For production layouts (Caddy, unified or split), see [`deploy/README.md`](deploy/README.md).

### Authentication

The server resolves each request into a `Principal` via an authenticator chosen by
the `AUTH_MODE` environment variable:

| `AUTH_MODE` | Behaviour | Required vars |
|---|---|---|
| `anonymous` (default) | every request is anonymous — run behind your own perimeter | — |
| `apikey` | callers authenticate with an `X-API-Key` header | `API_KEY` |
| `jwt` | verifies a `Bearer` JWT's signature (JWKS), issuer, audience and expiry | `JWT_JWKS_URL` (and optionally `JWT_ISSUER`, `JWT_AUDIENCE`) |
| `dev` | **local offline login, insecure — never in production** | `DEV_AUTH_SECRET` (optional) |

A request with no credentials proceeds as anonymous; one with present-but-invalid
credentials is rejected with `401`. Public endpoints (e.g. `/go/:key` redirects)
work without authentication.

A short link that can't redirect (unknown, expired, not active yet, click limit used up, server error)
answers a browser (`Accept: text/html`) with a small "link unavailable" page in its language and
everyone else with the usual JSON error, with the same status (404 / 429 + `Retry-After` / 500). See
docs/CLICK_EVENTS.md, "When a link can't redirect".

#### Local login without AWS (`AUTH_MODE=dev`)

To exercise authenticated flows offline (no Cognito), run the server in dev mode:

```sh
cd server && AUTH_MODE=dev go run .
```

It mounts `POST /dev/login`, which find-or-creates a customer by email and returns a
locally-signed token:

```sh
curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"email":"dev@test.com","name":"Dev User"}' http://localhost:8080/dev/login
# -> {"accessToken":"…","idToken":"…","sub":"…","email":"dev@test.com"}
```

Send that token as `Authorization: Bearer <accessToken>` and you are scoped to that
user. The `ui/auth.html` page uses this automatically when "localhost" is selected —
enter an email and click Login. Tokens are HS256-signed with `DEV_AUTH_SECRET`
(a well-known default if unset); dev mode must never run in production.

### Authorization & organizations (multi-tenancy)

Access is organization-scoped. A user (`customer`) reaches resources **through an
organization it is a member of**; membership carries a role (`admin`/`member`).
Platform-level `superadmin` lives in its own table and bypasses org scoping. The full
design is in [`docs/AUTHZ.md`](docs/AUTHZ.md). Two things matter when calling the API:

- **`X-Org-Id` header** selects the *active organization* for a request. Org-scoped
  endpoints (campaigns, short URLs, landing pages, …) require it — a user may belong to
  several orgs, so the server won't guess. Omitting it yields `403`.
- **`SUPERADMIN_EMAILS`** (comma-separated) bootstraps the genesis superadmin: a user
  registering with a listed email is granted `superadmin` (only an operator can set the
  env var, so no one can self-promote).

Walk the whole flow locally against a throwaway database (keeps any existing data safe):

```sh
# 1. create a database for the demo and load the schema.
#    "shorturl" is just the database name — pick any name you like; it only has
#    to match the database in DB_URL below. (TEMPLATE template0 is not a name you
#    choose: it tells Postgres to clone its built-in pristine template, so you
#    start from a clean, empty database and leave any existing data untouched.)
export PGPASSWORD=postgres
psql -h localhost -U postgres -c "CREATE DATABASE shorturl TEMPLATE template0;" postgres
psql -h localhost -U postgres -d shorturl -f shared/db/create.sql

# 2. run the server in dev mode against it (DB_URL ends with the database name)
cd server
DB_URL=postgres://postgres:postgres@localhost:5432/shorturl \
DB_USER=postgres DB_PASSWORD=postgres \
AUTH_MODE=dev DEV_AUTH_SECRET=demo-secret \
SUPERADMIN_EMAILS=root@acme.test \
go run .
```

```sh
# in another shell
B=http://localhost:8080

# register (returns a token; the new user has 0 organizations)
TOKEN=$(curl -s -X POST $B/dev/login -d '{"email":"alice@acme.test"}' | jq -r .accessToken)

# create your organization (you become its admin) and capture its id
OID=$(curl -s -X POST $B/organizations -H "Authorization: Bearer $TOKEN" -d '{"name":"Acme"}' | jq -r .id)

# list your organizations (the client's 0 / 1 / many landing decision)
curl -s $B/organizations -H "Authorization: Bearer $TOKEN"

# create and list resources in that org — note the X-Org-Id header
curl -s -X POST $B/campaigns -H "Authorization: Bearer $TOKEN" -H "X-Org-Id: $OID" -d '{"name":"Launch"}'
curl -s      $B/campaigns -H "Authorization: Bearer $TOKEN" -H "X-Org-Id: $OID"
```

Expected behaviour: a campaign request **without** `X-Org-Id` returns `403`; a second
user cannot see or touch the first org's resources; an anonymous request returns `401`;
and a user who registered with a `SUPERADMIN_EMAILS` address sees across all orgs.

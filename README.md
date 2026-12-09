# lnk.by

Multi-cloud URL tracking system in Go.

The code is a Go workspace (`go.work`) with several modules: `shared` (business
logic), `aws` (Lambda handlers), and `server` (a standalone HTTP server that runs
the same logic). Build and test commands operate across all of them.

## Prerequisites

- **Go 1.25 or newer** (the module `go` directive pins `1.25.12`; the toolchain
  fetches it automatically).
- Nothing else is required to build or test. The integration tests start their own
  throwaway PostgreSQL via [`embedded-postgres`](https://github.com/fergusstrange/embedded-postgres),
  so no database setup is needed.

## Build and test

A `makefile` wraps the common tasks. The default target runs the full check and
**stops at the first build, vet, or test failure**:

```sh
make            # build -> vet -> test (like `mvn clean install`)
make clean all  # same, but clean bin/ and coverage.out first
```

Individual targets:

```sh
make build      # compile every package
make vet        # go vet across all modules
make test       # run all tests and print a coverage summary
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

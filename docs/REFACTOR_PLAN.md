# Refactor Plan: push HTTP out of the service layer

Status: in progress (branch `refactor/service-errors`).

## Goal
`shared/service/*` returns **typed values + typed domain errors** — no `net/http`, no JSON
marshaling. Each transport (the Lambda adapter and the gin server) owns the single place that
maps a domain error → HTTP status + JSON body.

Why: (1) the service layer becomes independently testable (assert values and `errors.Is`,
not HTTP status codes and JSON-string parsing); (2) the shortener core becomes embeddable as
a library (consumers get `(*ShortURL, error)`, not `(int, "json")`); (3) the error→status
mapping lives in one place per transport instead of being scattered through the services.

## Target layering
```
Lambda main / gin handler
aws/adapter  |  server/main   → transport.Respond(successStatus, value, err) (int, string)   ← only http/json
shared/service/*  →  (value, error) + sentinel errors                                         ← pure logic
shared/db                                                                                     ← unchanged
```

## Step 1 — Domain errors (`shared/service/errors.go`)
```go
ErrInvalidInput // bad JSON / unparseable id
ErrValidation   // Validate() failed (wraps ErrNameRequired, ErrIDManagedByServer)
ErrNotFound     // pgx.ErrNoRows, ParseID fail
ErrConflict     // pgx.ErrTooManyRows, duplicate-key attempts exhausted
```
Status mapping preserves today's codes exactly:

| Condition | status | sentinel |
|---|---|---|
| JSON unmarshal fail | 400 | ErrInvalidInput |
| Validate() fail | 400 | ErrValidation |
| ParseID fail | 404 | ErrNotFound (preserve; revisit to 400 later) |
| pgx.ErrNoRows | 404 | ErrNotFound |
| pgx.ErrTooManyRows | 409 | ErrConflict |
| duplicate key, exhausted | 409 | ErrConflict |
| body read / marshal / finalizer | 500 | unwrapped (default 500) |

## Step 2 — Transport helper (`shared/transport/http.go`, new package)
`StatusFor(err) int` and `Respond(successStatus int, value any, err error) (int, string)`.
Owns the `net/http` + `json` that used to live in `crud.go` (`failed`/`marshal`/`failure`).
Both `aws/adapter` and `server` import it (no duplicated switch).

## Step 3 — `shared/service/crud.go`
Drop `net/http`, `failed`, `Failed`, `marshal`. New signatures:
- `Create` / `CreateRecord` / `CreateFromReqBody` → `(T, error)`
- `Retrieve` / `retrieve` / `withConn` → `(T, error)` (map pgx errors → sentinels)
- `Update` / `UpdateFromReqBody` → `(T, error)`
- `Delete` → `error`
- `List` → `([]T, error)`
- delete `RetrieveValueAndMarshalError`; add `RetrieveValue(...) (T, error)` (keeps the
  `args ...string` day/hour Sprintf used by redirect)

## Step 4 — Per-entity services
- `shorturl.CreateShortURL` → `(*ShortURL, error)`
- `landingpage.CreateLandingPage` → `(*LandingPage, error)`
- `shorturl.GetLimitExceededMessage` stays `(string, int)` (domain data, not HTTP)

## Step 5 — Lambda side (`aws/`)
- `aws/adapter/adapter.go`: generic Create/Retrieve/Update/Delete/List call the new
  `(value,error)` services and build responses via `transport.Respond`. This fixes all 25
  CRUD lambdas (their `main.go` files are unchanged — they call `adapter.X`).
- Special mains (6): `shorturl/create`, `landingpage/create`, `redirect`, `user/created`,
  `template/list`. `stats/record` is already clean (returns `error`).

## Step 6 — Server (`server/main.go`)
Add `respond(c, successStatus, value, err)` via `transport.Respond`; update the gin handlers.

## Step 7 — Tests
Update `shared/test/service/crud.go` helpers to the new API; adapt the 6 tests' assertions
(status → value/error). Keep them green at each stage. Add focused new coverage where cheap.

## Step 8 — Verify
`go build ./shared/... ./aws/... ./server/...` → `go test ./...` → `go vet` → server smoke test.

## Out of scope (separate, bigger)
Unifying the two wiring layers into a single declarative route table (so endpoints aren't
registered twice). Do it after this, if at all.

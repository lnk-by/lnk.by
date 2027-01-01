# Browser tests (Playwright)

Real headless Chromium against the real server: signup, links, campaigns, every menu screen, the
superadmin console, language switching. The unit tests (`npm test`, vitest + jsdom) can't catch a
screen that crashes against the real API, a route that 404s or a broken session; these do.

## Run

From the repo root:

```sh
make e2e                                       # everything
make e2e E2E_ARGS="e2e/links.spec.ts"          # one file
make e2e E2E_ARGS="--headed --workers=1"       # watch it
make e2e E2E_ARGS="--repeat-each=3"            # hunt flaky tests
npx --prefix web playwright show-report web/playwright-report   # the last run's report, with traces
```

`make e2e` builds `web/dist`, `bin/server` and `bin/e2eserver`, and installs Chromium the first time
(~110 MB, in `~/.cache/ms-playwright`). In CI it is `.github/workflows/e2e.yml`; a failed run uploads the
report with a trace (DOM, network and console per step) of each failed test.

After `make e2e` has built everything once, `cd web && npm run e2e:ui` opens Playwright's UI mode, and
`npx playwright codegen http://localhost:8089` records clicks into code against a running server.

## How it works

- **`shared/test/e2eserver`** starts an embedded Postgres (the same one the Go tests use) with
  `create.sql`, then `bin/server` on :8089 serving `web/dist` (unified mode). The server gets a fixed
  configuration and **does not read `server/.env`** (`ENV_FILE=off`): local password auth, the log
  mailer (signup needs no email), `SUPERADMIN_EMAILS=e2e-admin@example.test`, background loops off, no
  GeoIP database (`GEOIP_DB` points nowhere, so Analytics shows the "no cities on this server" state).
  A click's place comes only from test-only edge geo headers (`X-E2E-Country`, `X-E2E-Region`,
  `X-E2E-City`, as a CDN would pass them): a spec sends them with a visit to click "from" a city.
  SIGTERM stops the server and removes the database.
- **Playwright starts the launcher itself** (`webServer` in `playwright.config.ts`). Locally it reuses one
  that is already running on :8089 (start `bin/e2eserver` by hand to keep a database between runs).
- **`auth.setup.ts`** makes sure the two test accounts exist, signs them in and saves the sessions in
  `e2e/.auth/`; tests start signed in with `test.use({ storageState: users.user.state })`.
- **`fixtures.ts`** `test` fails a test whose page logged a console error or threw, even if its
  assertions passed. `shorten` creates a link and deletes it after the test.

## Writing tests

- Find elements the way a user does: `getByRole`, `getByLabel`, visible text. No CSS classes unless
  nothing else exists.
- Don't sleep: `expect(...)` retries until the timeout.
- Tests run in parallel against one database: create your own data with `unique()` names and look only
  for that; delete what counts against a plan limit (the Free plan has 25 links, 1 campaign).
- Signup is rate-limited (15 an hour per IP); sign up a new account only when the test is about a new
  account.
- Some actions have side effects on the account: a malformed or flagged target counts towards the
  auto-block (`shorturl/screening.go`), so such tests use an account of their own.
- A known bug can be pinned with `test.fail()` and a comment; when it's fixed the run says so.

## Node

CI uses Node 24 (`make ci` warns when yours differs); current Playwright releases need Node 20 or
later. Run Playwright from `web/` (`npx playwright ...`) or with `make e2e_report`: from another
folder `npx` downloads a different Playwright instead of the project's.

# Setup, install & packaging — PLAN (not built yet)

A planning doc for turning the standalone server into something you (and a self-hosting customer) can
install and configure in one step. Revisit when packaging the product. Related: `docs/AUTH.md`,
`server/.env.example`, and the pre-prod secrets note.

## The deliverable

A standalone install is: **server binary + web assets + migrations + a `setup` script**. One command
collects config, writes `.env` next to the binary, sets up the DB, and you're running. The same
procedure is how a customer installs their own server — so this doubles as customer onboarding.

Ties to two roadmap items: **"move the UI under the server" (#3)** and **"sell the standalone server"
(#4)**. The setup script is the install UX for both.

## The `setup` script

An interactive wizard (`lnkby setup` / `./setup.sh`) that writes `server/.env`:

- **Keep almost everything optional.** Press Enter to skip any OAuth provider or SMTP — a customer may
  want only email+password, or only Google. Required is small: DB connection, `APP_BASE_URL`, auth mode.
- **Auto-generate `SESSION_SECRET`** — generate a long random value, never prompt for it. Same for any
  internal secret. The operator shouldn't have to invent or type it.
- **Don't echo secrets** — read with no-echo (so nothing lands in scrollback / shell history), then
  `chmod 600` the resulting `.env` and own it by the service user.
- **Run DB setup** as part of it — create the schema + apply migrations on first run (the server has a
  `DB_INIT_SCRIPT` hook for `create.sql`), so install is one step, not "write .env then run SQL by hand."
- **Non-interactive mode too** — a flag/env-driven or answer-file path so the same thing works in
  Docker / Terraform / Ansible / CI, not just a human at a prompt.
- **Safe re-runs** — if `.env` exists, update/append (and back it up), don't clobber. Operators re-run
  it later to add a provider.
- **Optional validation** — test the DB connection (and SMTP, if given) before finishing.

### Config the script collects (see `server/.env.example` for the full list)
- **DB (required):** `DB_URL`, `DB_USER`, `DB_PASSWORD`.
- **Auth (required):** `AUTH_MODE=local`, `APP_BASE_URL`; `SESSION_SECRET` auto-generated.
- **Password policy (optional):** `PASSWORD_MIN_LENGTH`, `PASSWORD_MAX_LENGTH`, `PASSWORD_REQUIRE_MIXED`.
- **Email (optional):** `MAIL_TRANSPORT=smtp` + `SMTP_HOST/PORT/USER/PASS` + `MAIL_FROM`
  (`REQUIRE_EMAIL_VERIFICATION` override). Without it, signup auto-verifies and codes/invites log only.
- **Social login (optional, per provider):** `OAUTH_<P>_CLIENT_ID` / `_CLIENT_SECRET` for google / github
  / facebook / linkedin; Apple needs `OAUTH_APPLE_CLIENT_ID` + `_TEAM_ID` + `_KEY_ID` + `_PRIVATE_KEY`.
  Register each provider's redirect URI as `${APP_BASE_URL}/auth/oauth/<provider>/callback`.
- **Deployment/proxy (optional):** `TRUSTED_PROXIES`, `TRUSTED_PLATFORM`, `GEO_COUNTRY_HEADER`.
- **Stats retention (optional):** `STATS_PURGE_INTERVAL` (default `24h`, `off` to disable) runs the click job:
  it creates monthly `click_event` partitions ahead and drops months past the longest plan history, after adding
  their clicks to the links' lifetime totals. `CLICK_ARCHIVE` (`s3://bucket/prefix/` or `file:///dir/`) receives
  the clicks of plans that keep stats without limit before their month is dropped. Unset: such months are kept
  (docs/CLICK_EVENTS.md).
- **Visitor codes (optional):** `VISITOR_KEY` encrypts the per-period secrets behind the anonymous visitor
  codes (unique / returning visitors). Unset: a key derived from `SESSION_SECRET` is used.

## Two tiers (same script, different hardening)

- **Customer self-host:** `.env`-from-script (locked down: `chmod 600`, hardened box, EBS encryption) is
  the realistic delivery — they don't have your AWS account. This is THE model for the sold product.
- **Your hosted prod:** use the script to seed, then layer **AWS SSM Parameter Store / Secrets Manager**
  (read via the instance IAM role) so secrets aren't on disk — see the pre-prod secrets note. Also scrub
  secret-logging first (`postgres.go` logs the DB password; the dev log-mailer prints email bodies, which
  now include reset links and one-time codes).

## The "UI under the server" switch: DONE (commit 4a5c5f7)

`SERVE_UI=<web/dist>` makes the Go server serve the SPA with an `index.html` fallback, so one process
serves everything. Leave it unset for a split deployment. The API base is runtime config
(`env-config.js` → `window.__ENV__.apiBase`), so one build runs in every layout. Copy-paste setups for
dev, unified and split (Caddyfiles + per-layout `env-config.js`) are in **`deploy/README.md`**.
Cross-origin split (API on its own domain) still needs server-side CORS, and it isn't built.

## `/v1` API prefix: deferred to the packaging pass

Do it when the real hosts are set up, not before. It moves every route under `/v1`, including
`/auth/oauth/<p>/callback`, so every OAuth provider needs its redirect URI registered again. That
registration happens anyway for the real domain, so do both together. Two options:
- **A: real server-side `/v1`.** The server can serve v1 and v2 side by side later. Cost: every
  route, every test path and `openapi.yaml` change, plus the vite proxy and the Caddyfiles.
- **B: `/v1` at the edge.** Caddy strips `/v1` (as it strips `/api` today), and the server learns its
  public prefix for the URLs it builds (OAuth redirect, email links). Much less code churn.

## When revisiting, build order

1. ~~"UI under the server" (#3)~~ done. Decide `/v1` (above) together with the real hosts.
2. `setup` script (interactive + non-interactive, auto-gen secret, runs migrations, 600 perms).
3. Package: binary + web assets + migrations + setup script (+ a systemd unit / Dockerfile example).
4. Hosted-tier hardening: SSM/Secrets-Manager loading + scrub secret-logging.

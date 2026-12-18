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

## Two tiers (same script, different hardening)

- **Customer self-host:** `.env`-from-script (locked down: `chmod 600`, hardened box, EBS encryption) is
  the realistic delivery — they don't have your AWS account. This is THE model for the sold product.
- **Your hosted prod:** use the script to seed, then layer **AWS SSM Parameter Store / Secrets Manager**
  (read via the instance IAM role) so secrets aren't on disk — see the pre-prod secrets note. Also scrub
  secret-logging first (`postgres.go` logs the DB password; the dev log-mailer prints email bodies, which
  now include reset links and one-time codes).

## The "UI under the server" switch (needed for a single-binary install)

Today: SPA on vite `:5173` proxying `/api` → Go `:8080`. For a one-process install, serve the SPA from
the Go server on one origin. What changes together:
- **`APP_BASE_URL`** → the single origin (e.g. `http://localhost:8080` or the real domain). This is also
  the switch that selects the OAuth redirect URI (register both dev + prod URIs with each provider).
- **Drop the vite `/api` + `/auth/oauth` proxies** (same-origin now).
- **`VITE_API_BASE`** → same-origin (empty) at build time, since the API lives at the server's own paths.
- **SPA fallback routing** on the server: return `index.html` for non-API paths so `/login`,
  `/auth/callback`, `/reset`, etc. resolve to the React app. (The server serves `/ui` + landing pages
  today but not the SPA with fallback.)

## When revisiting, build order

1. "UI under the server" (#3): SPA fallback serving + config, so a single binary serves everything.
2. `setup` script (interactive + non-interactive, auto-gen secret, runs migrations, 600 perms).
3. Package: binary + web assets + migrations + setup script (+ a systemd unit / Dockerfile example).
4. Hosted-tier hardening: SSM/Secrets-Manager loading + scrub secret-logging.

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
- **Deployment/proxy (optional):** `TRUSTED_PROXIES`, `TRUSTED_PLATFORM`, `GEO_COUNTRY_HEADER` (and
  `GEO_REGION_HEADER`, `GEO_CITY_HEADER` when a CDN passes a city).
- **GeoIP (optional):** `GEOIP_DB` / `GEOIP_DIR`, `GEO_CITY` (`on`/`off`), `GEOIP_RELOAD`; the script should offer
  to run `scripts/geoip-download.sh` (below) and, with a MaxMind key, install a cron entry for it.
- **Stats retention (optional):** `STATS_PURGE_INTERVAL` (default `24h`, `off` to disable) runs the click job:
  it creates monthly `click_event` partitions ahead and drops months past the longest plan history, after adding
  their clicks to the links' lifetime totals. `CLICK_ARCHIVE` (`s3://bucket/prefix/` or `file:///dir/`) receives
  the clicks of plans that keep stats without limit before their month is dropped. Unset: such months are kept
  (docs/CLICK_EVENTS.md).
- **Visitor codes (optional):** `VISITOR_KEY` encrypts the per-period secrets behind the anonymous visitor
  codes (unique / returning visitors). Unset: a key derived from `SESSION_SECRET` is used.

## GeoIP database: include or exclude (built)

Click countries and cities come from a local `.mmdb` file (docs/ANALYTICS.md, "Cities"). Which database a
distribution may carry is decided by its licence:

| | MaxMind GeoLite2 (City / Country) | DB-IP Lite (City / Country) |
|---|---|---|
| May we bundle it in a distribution we hand out? | **No.** The GeoLite EULA forbids disclosing the databases to third parties without MaxMind's written consent, and binds each user to replace a release within 30 days of a newer one. | **Yes.** CC BY 4.0: redistributable with attribution. |
| How the operator gets it | `scripts/geoip-download.sh` with **their own** free licence key (`MAXMIND_LICENSE_KEY`, optionally `MAXMIND_ACCOUNT_ID`) | bundled at build time, or the same script without a key |
| Updates | weekly releases; the operator must update at least every 30 days (cron) | monthly; optional |
| Attribution | shown automatically on the Analytics page | shown automatically on the Analytics page |

So: **the distribution never contains a MaxMind database.** It always contains the download script and these docs;
a DB-IP database is included only when asked for.

* **Binaries:** `make artifacts GEO=none|city|country` (default `none`). `city`/`country` downloads DB-IP City/Country
  Lite into `bin/geoip/` next to the binaries; `none` bundles nothing.
* **Docker:** `docker build --build-arg GEO=none|city|country -f server/Dockerfile .` (same meaning; the image looks in
  `GEOIP_DIR=/app/geoip`, a volume in `docker-compose.yaml`). The image used to copy `server/GeoLite2-Country.mmdb` from
  the build context, which put a MaxMind database into every image; that is gone.
* **At install / first start (MaxMind, or DB-IP when not bundled):**

  ```sh
  # MaxMind (better accuracy; the key is the operator's own):
  MAXMIND_LICENSE_KEY=… scripts/geoip-download.sh --source maxmind --edition city --dir /var/lib/lnkby/geoip
  # or DB-IP Lite, no key:
  scripts/geoip-download.sh --source dbip --edition city --dir /var/lib/lnkby/geoip
  # keep MaxMind fresh (twice a week):
  # 17 4 * * 2,5  MAXMIND_LICENSE_KEY=… /opt/lnkby/scripts/geoip-download.sh --source maxmind --dir /var/lib/lnkby/geoip
  ```

  Set `GEOIP_DIR=/var/lib/lnkby/geoip` (or `GEOIP_DB` to the file). The running server picks up a new file within
  `GEOIP_RELOAD` (5 minutes), no restart. Docker: `docker compose run --rm -e MAXMIND_LICENSE_KEY server
  scripts/geoip-download.sh --dir /app/geoip`.
* **Country only / no cities:** `--edition country`, or keep a City file and set `GEO_CITY=off`. Without any file
  the server runs with every click's country `UNKNOWN`.
* **Paid feature:** cities are shown only to plans with `cityStats` (Pro and Enterprise by default); an installation
  without a City database just shows the Cities card's "no cities on this server" note.

The script is idempotent (skips the download when the installed release is the published one), verifies the archive
(MaxMind: its SHA-256 file; DB-IP: gzip integrity) and the MMDB marker, and replaces the file with an atomic rename.
It never puts the licence key on a command line or in its output.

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

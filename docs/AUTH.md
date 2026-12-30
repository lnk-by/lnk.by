# Authentication design — self-contained local auth

## Goal

Make the server a **complete identity provider** for the self-hosted / standalone product, while
keeping the existing managed-IdP (Cognito/OIDC) path for the hosted SaaS tier. One feature solves
three problems at once:

1. **Dev/prod parity** — run the exact same auth locally and in a self-hosted prod.
2. **A sellable standalone server** — a customer on their own box cannot use *our* Cognito, so the
   server must authenticate users itself.
3. **The "right" open-core auth** — email+password out of the box, OIDC as an optional upgrade.

## Current state (what exists)

- `auth.Authenticator` is a clean seam: `Authenticate(r *http.Request) (*Principal, error)`, selected
  at startup by `AUTH_MODE` (`anonymous` | `dev` | `apikey` | `jwt`).
- The server **validates** tokens; it does not issue end-user credentials. `jwt` mode verifies
  Cognito JWTs (JWKS, issuer/audience, `cognito:groups` → roles).
- `dev` mode already **mints and validates** HS256 session JWTs with a shared secret
  (`GenerateDevToken` / `DevAuthenticator`) — the template for local sessions.
- `Login.tsx` only calls `/dev/login` (email, no password). **There is no user-facing signup/login.**
- Account block/cancel is enforced in the **authz pipeline** (`authz.Resolve` loads `customer.StatusOf`,
  `authzMiddleware` rejects `AccountBlocked()`), *not* at the token layer — so stateless session tokens
  are safe: a blocked user is rejected even while holding a valid token.

## Non-goals (v1)

- Social login (Google/GitHub). Fits later as additional OIDC providers.
- SSO/SAML, MFA/TOTP. Design leaves room; not built now.
- Org-level IdP federation. Later.

## AUTH_MODE matrix after this work

| Mode | Issues creds? | Use |
|---|---|---|
| `anonymous` | — | run behind your own perimeter |
| `dev` | yes (no password) | fast local iteration, tests, demos — stays INSECURE |
| `apikey` | — | machine/service callers |
| `jwt` | no (external IdP) | **hosted SaaS** (Cognito/OIDC) |
| **`local`** (new) | **yes (password)** | **self-hosted / standalone product; realistic local dev** |

The hosted tier runs `jwt`; the standalone product ships `local`. Local dev can run either — `local`
for parity, `dev` for speed.

## Data model

Add to `customer` (migration `00NN_local_auth.sql` + `create.sql`):

```sql
ALTER TABLE customer ADD COLUMN password_hash  TEXT;              -- bcrypt; NULL for IdP/dev users
ALTER TABLE customer ADD COLUMN email_verified BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE customer ADD COLUMN pw_changed_at  TIMESTAMPTZ;       -- reset-token invalidation anchor
-- Case-insensitive email uniqueness for *live* accounts (cancelled/deleted may repeat):
CREATE UNIQUE INDEX idx_customer_email_live ON customer (lower(email)) WHERE status NOT IN ('cancelled','deleted');
```

`password_hash NULL` ⇒ this account authenticates via an external IdP or dev mode; it can't local-login
until it sets a password. Existing data: there's currently **no** unique constraint on `email`, so the
migration must first resolve any duplicate live emails (report + pick the active row) before adding the
index — a one-time data check in the migration PR.

## Session tokens

Reuse the dev pattern, hardened:

- On signup/login the server mints an **HS256 session JWT** signed with `SESSION_SECRET` (required in
  `local` mode; **no** well-known default — refuse to start without it). Claims: `sub`, `email`,
  `roles`, `exp`.
- `LocalAuthenticator` validates it exactly like `DevAuthenticator` (shared code; different secret and
  no insecure default).
- **Access TTL** ~24h to start. Refresh is optional for v1: a sliding token (re-issued on activity) or
  a longer refresh token come later. Keep it a single access token first.
- **Revocation**: none needed at the token layer — block/cancel already rejects at authz. A global
  "log everyone out" = rotate `SESSION_SECRET`.

## HTTP endpoints (mounted only when `AUTH_MODE=local`)

All under `/auth`, all anonymous-accessible, all rate-limited (see Security):

| Method | Path | Body | Returns |
|---|---|---|---|
| POST | `/auth/signup` | `{email, name, password}` | `202` (verification sent) or `200 {accessToken,...}` if verification disabled |
| POST | `/auth/login` | `{email, password}` | `200 {accessToken, sub, email}` / `401` / `403` (unverified/blocked) |
| POST | `/auth/verify-email` | `{token}` | `200 {accessToken,...}` (verifies + logs in) |
| POST | `/auth/resend-verification` | `{email}` | `202` (always, to avoid enumeration) |
| POST | `/auth/request-reset` | `{email}` | `202` (always) |
| POST | `/auth/reset` | `{token, password}` | `200` |
| POST | `/auth/logout` | — | `204` (client drops the token; stateless) |

`signup` reuses `tenant.RegisterCustomer` (customer + default org + entitlements, atomically), then
sets `password_hash`. Responses are **enumeration-safe**: `request-reset`/`resend` always `202`
regardless of whether the email exists; `login` returns a generic `401` for both unknown-email and
bad-password.

## Password hashing

`bcrypt` (`golang.org/x/crypto/bcrypt`, promote to a direct dep), cost **12**. `CompareHashAndPassword`
is constant-time. New `auth` helpers: `HashPassword(string) (string, error)`, `CheckPassword(hash,
pw string) bool`.

**Password policy — instance-level, configurable.** `auth.Policy()` resolves hardcoded defaults
overridable by env; an always-on deny-list rejects the most common passwords. `/config` exposes the
min length so the signup UI hint stays accurate. Per-org/per-user policy is deliberately NOT done —
password is a user-global property validated at signup *before* any org exists, so it doesn't map to
the org/entitlement model (revisit only with enterprise/org-owned identity, keyed off the customer
entitlement with `root` as the floor).

| Env | Default | Notes |
|---|---|---|
| `PASSWORD_MIN_LENGTH` | 10 | clamped up to a hard floor of 8 — can tighten, not weaken |
| `PASSWORD_MAX_LENGTH` | 200 | guards against huge-input bcrypt DoS |
| `PASSWORD_REQUIRE_MIXED` | true | require letters + a digit/symbol |

## Verify & reset tokens (stateless, no table)

Purpose-scoped, short-lived HS256 tokens signed with `SESSION_SECRET`:

- **Verify**: `{sub, purpose:"verify", exp:+24h}`.
- **Reset**: `{sub, purpose:"reset", exp:+1h}`, signed with `SESSION_SECRET + customer.pw_changed_at`.
  Because the signing material includes `pw_changed_at`, a reset token becomes **single-use**: the
  moment the password changes (which bumps `pw_changed_at`) every outstanding reset token for that user
  is invalid. No reset table, no cleanup job.

## Email (new dependency)

A small `mailer` package — an interface with pluggable transports:

```go
type Mailer interface { Send(ctx, to, subject, textBody, htmlBody string) error }
```

- Transports by `MAIL_TRANSPORT`: `log` (default — prints the message/link to the server log; perfect
  for dev and for a self-hoster who hasn't configured email), `smtp` (host/port/user/pass env), `ses`
  (reuse the AWS SDK already vendored).
- **Graceful degradation**: if `MAIL_TRANSPORT=log` (or unset), signup **auto-verifies** (or logs the
  verification link) so a self-hoster isn't locked out before configuring SMTP. When a real transport
  is set, verification is required. Controlled by `REQUIRE_EMAIL_VERIFICATION` (default: on iff a real
  transport is configured). Superadmin-bootstrap emails (`SUPERADMIN_EMAILS`) are always auto-verified.
- Templates: plain + minimal HTML for "verify your email" and "reset your password". Deliverability
  (SPF/DKIM/DMARC) is an ops concern tracked separately.

## Passwordless login (one-time code)

An optional sign-in method where the user types their email and a **6-digit code** instead of a
password. The **code is the auth tool and is channel-agnostic**: `service/logincode` generates/stores/
verifies the code, and a `Channel` delivers it (email is the first `Channel`; SMS/WhatsApp are future
implementations — the channel name is a code constant, not a DB enum, so adding one is a code change,
not a migration). Codes are bcrypt-hashed in `login_code`, single-use, 10-min expiry, 5-attempt lockout,
and rate-limited. `POST /auth/request-code` (emails a code; requires a real mail transport) →
`POST /auth/verify-code` → `localauth.ResolveEmailLogin` find-or-creates a verified, passwordless account
and issues a session. Shown on the login screen only when `mailEnabled`; password stays the fallback.

## Security

- **Brute force**: per-email + per-IP throttle on `/auth/login` and `/auth/reset` (in-memory token
  bucket for v1; note it's per-instance — fine for the single-box standalone, revisit for multi-instance
  hosted). Optional soft lockout after N failures.
- **Enumeration**: generic errors + always-`202` on reset/resend (above).
- **Timing**: always run a bcrypt compare on login even when the email is unknown (compare against a
  dummy hash) so response time doesn't leak existence.
- **Secrets**: `local` mode refuses to start without `SESSION_SECRET`; `dev` mode keeps its well-known
  default and logs the INSECURE warning (unchanged).
- **Transport**: assumes TLS terminated in front (Lightsail LB / Caddy / CloudFront) — same assumption
  as the rest of the app.

## Frontend

Replace the dev-only `Login.tsx` with a real flow (shown when the server reports `local` mode via a
tiny `/auth/config` or the existing `/config`):

- **Login** (email + password, "forgot password?" link).
- **Sign up** (email, name, password) → "check your email" state.
- **Verify email** route (`/verify?token=`) → verifies, stores the returned token, redirects in.
- **Forgot / Reset password** routes.
- New `api.*` methods for each endpoint; `session.signIn(token,email)` unchanged.
- `dev`-mode build keeps the current email-only form (detected via config), so nothing regresses.

## Testing

- **Unit**: `HashPassword`/`CheckPassword`; verify/reset token mint+parse incl. single-use via
  `pw_changed_at`; `LocalAuthenticator` accept/reject.
- **httptest + DB**: full journey — signup → (verify) → login → authenticated call → request-reset →
  reset → old-token-now-invalid → login with new password. Blocked-account login is rejected.
- **Enumeration/timing**: unknown email and bad password return the same shape.

## Rollout / coexistence

- Additive: new mode + endpoints + columns; `dev`/`jwt`/`anonymous` unchanged. The hosted SaaS keeps
  `jwt` (Cognito); nothing forces migration.
- A later **`ChainAuthenticator`** can accept *both* a Cognito JWT and a local session token (same
  deployment offering both), if the hosted tier ever wants in-app password accounts too. Out of scope
  for v1.

## Social / OAuth login (Google, Facebook, Apple, GitHub, …)

Two models, matching the hosted-vs-standalone split:

### Hosted SaaS tier — (almost) free
Cognito user pools **federate** social providers natively. Enable Google/Facebook/Apple as identity
providers in the pool, and the server needs **no new code**: it already validates the resulting Cognito
JWT (`AUTH_MODE=jwt`, `cognito:groups` → roles). So for lnk.by-hosted, social login is a Cognito config
task, not a server feature.

### Standalone / self-hosted — the server runs the OAuth flow itself
A self-hosted box can't use our Cognito, so the server implements the **OAuth 2.0 authorization-code
flow** directly. This is additive to local auth — it's just another way to *produce a verified identity*,
after which it mints the **same session JWT** and reuses `tenant.RegisterCustomer`.

Flow (only when the provider is configured):

1. `GET /auth/oauth/:provider/start?next=…` → redirect to the provider's authorize URL with
   `client_id`, `redirect_uri`, `scope`, a signed **state** (carries `next` + nonce, HS256 with
   `SESSION_SECRET`, short TTL — stateless CSRF protection), and **PKCE** (`code_challenge`).
2. Provider redirects back to `GET /auth/oauth/:provider/callback?code=&state=`. Server verifies the
   state signature, exchanges `code` (+ PKCE verifier) for tokens.
3. Extract the identity: **OIDC providers** (Google, Microsoft, Apple) → verify the `id_token` (issuer,
   audience, nonce) and read `sub`/`email`/`email_verified`/`name`. **Plain OAuth2 providers**
   (Facebook, GitHub) → call their userinfo endpoint (Graph `/me`, GitHub `/user`) for the same fields.
4. Resolve the account (see linking below), mint our session JWT, redirect to `next`.

### Provider abstraction

```go
type OAuthProvider interface {
    Name() string
    AuthCodeURL(state, codeChallenge string) string
    Exchange(ctx, code, codeVerifier string) (Identity, error) // {Subject, Email, EmailVerified, Name}
}
```

Implemented with stdlib (no `x/oauth2`/`go-oidc`). **Google, GitHub, Facebook, LinkedIn** read identity
from the provider's **userinfo** endpoint after the code exchange (GitHub falls back to `/user/emails`).
**Apple** is the exception and needs special handling: no userinfo endpoint (identity comes from the
token response's **`id_token`** JWT), the client secret is a **signed ES256 JWT** generated per request
from a `.p8` key (config: `OAUTH_APPLE_CLIENT_ID` service id, `_TEAM_ID`, `_KEY_ID`, `_PRIVATE_KEY`),
and it **POSTs** the callback (`response_mode=form_post`), so the callback route accepts POST too. Per-provider config via env, e.g.
`OAUTH_GOOGLE_CLIENT_ID` / `OAUTH_GOOGLE_CLIENT_SECRET` (+ `_ISSUER`/`_SCOPES` for custom OIDC); a
provider is "enabled" iff its client id/secret are set, and `/auth/config` lists the enabled ones so the
frontend renders the right "Continue with X" buttons.

### Identity linking (new `auth_identity` table)

Don't key accounts on provider email alone (emails change; same email across providers). Add:

```sql
CREATE TABLE auth_identity (
    customer_id UUID NOT NULL REFERENCES customer(id) ON DELETE CASCADE,
    provider    VARCHAR(32)  NOT NULL,   -- 'google','facebook','password',…
    subject     VARCHAR(255) NOT NULL,   -- provider's stable user id (OIDC 'sub')
    email       VARCHAR(255) NOT NULL,
    PRIMARY KEY (provider, subject)
);
```

Resolution on callback:
1. Match `(provider, subject)` → existing linked account → log in.
2. Else, if the provider asserts **`email_verified`** and an existing **verified** `customer` has that
   email → **link** (insert `auth_identity`) and log in.
3. Else → **sign up**: `tenant.RegisterCustomer`, insert the identity, mark `email_verified` (the
   provider verified it), log in.

A logged-in user can also hit `/auth/oauth/:provider/start?link=1` to attach a provider to their
existing account explicitly.

### Security notes specific to social login

- **Account-takeover via email:** only auto-link (step 2) when the provider says `email_verified` AND
  the target `customer` is itself verified. Otherwise require explicit, logged-in linking — this stops
  someone who creates a Google account on your address from absorbing your password account.
- **Pre-account takeover (as built):** step 2 does link to an *unverified* account, because the provider
  (or a one-time code, which follows the same rule) just proved the inbox and that person is the address's
  owner. The account is first *claimed* (`localauth.claimUnverified`): its password is cleared (and
  `pw_changed_at` bumped, voiding reset links) and every social login already attached is detached, then
  it is marked verified. Whoever signed up with the address before, and so set that password or linked a
  provider that doesn't verify emails, no longer gets in; the owner sets a password with a reset if they
  want one. A verified account keeps everything.
- **Unverified provider emails** (possible on Facebook/GitHub): never auto-link; force the explicit
  linking path or a one-time verification.
- Standard OAuth hygiene: exact `redirect_uri` match, signed `state`, PKCE, OIDC `nonce`, short state TTL.

### Where it lands in the plan

Social login is **PR-F**, strictly after local password auth (PR-A..E) ships — it depends on the
session-minting and `RegisterCustomer` plumbing those build, and adds the `auth_identity` table + the
provider layer. For the hosted tier you can turn on Google/Facebook via Cognito **today**, independent
of any of this.

## Phased implementation (PR plan)

1. **PR-A — password primitives + schema**: migration (`password_hash`, `email_verified`,
   `pw_changed_at`, email unique index + dup check), `auth` hashing helpers, `LocalAuthenticator`
   (+ promote bcrypt to a direct dep). Unit tests. No endpoints yet.
2. **PR-B — core endpoints**: `signup` / `login` / `logout` + `AUTH_MODE=local` wiring in `BuildRouter`
   and `SESSION_SECRET` enforcement. Verification **off** (auto-verify) in this PR. httptest journey.
3. **PR-C — mailer + verification + reset**: `mailer` package (log/smtp/ses), verify + reset endpoints
   and tokens, `REQUIRE_EMAIL_VERIFICATION`. Tests incl. single-use reset.
4. **PR-D — frontend**: Login/Signup/Forgot/Reset/Verify, client methods, config-driven mode switch.
5. **PR-E — hardening**: login/reset throttle, timing-safe unknown-email path, password policy.
6. **PR-F — social/OAuth (standalone)**: `auth_identity` table, `OAuthProvider` abstraction (generic
   OIDC + Facebook/GitHub adapters), `/auth/oauth/*` start+callback, linking rules, config-driven
   provider buttons. Independent of the hosted tier, which federates social via Cognito with no code.

## Open decisions (need a call before PR-B)

1. **Verification default for self-host**: auto-verify when no mailer (proposed) vs. always require and
   always log the link? (Proposed: auto-verify when `MAIL_TRANSPORT=log`.)
2. **Access-token TTL / refresh**: single 24h token now, refresh later (proposed) vs. build refresh now?
3. **Username**: email-only (proposed) vs. also allow a separate username?
4. **Existing duplicate-email data**: the migration must resolve any live duplicates before the unique
   index — is a hard fail (list them, operator fixes) acceptable, or auto-pick the active row?

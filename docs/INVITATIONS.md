# Invitations & sealed context — PR 2 (design)

Status: **design.** Builds on PR 1 ([`docs/AUTHZ.md`](AUTHZ.md)). Adds the ability for
an org admin to invite a teammate, plus member management and superadmin granting.

## The idea in one paragraph

An invitation is nothing special: an **expiring, single-use link** that lands on a
**signup/signin page** which, on submit, **joins you to an organization with a role**.
The link and the page are existing features (short URL, landing page). The only new
thing is the **grant** — "accepting *this* link makes you a `member` of *Acme*" — and it
must be **tamper-proof**. We build that as a small, reusable **sealed-context** primitive;
the invitation is its first instance.

## Security model — the rules that make it safe

These are invariants, not nice-to-haves:

1. **Trust only the seal.** The accept endpoint reads `organization_id` and `role`
   **only** from the server-side sealed payload — never from the posted form or URL. If it
   ever reads them from the request, a user edits "member → admin" and self-grants.
2. **Resolve, never redirect.** A sealed context is resolved **server-side** and its
   payload is never placed in a URL the browser navigates to. (A redirect would surface
   the params in the address bar — undoing the sealing.) Sealed contexts therefore live
   **off** the public redirect route (`/go/:key`) by construction, not behind a flag.
3. **Opaque token.** The handle is a generator-minted random token (like a short-URL key),
   distinct from any row id — not guessable, nothing useful to tamper with.
4. **Bearer ⇒ bound + expiring + single-use.** Whoever holds the link can use it, so a
   grant-bearing context is bound to the invited email, expires, and is consumed once.
5. **Integrity, not secrecy (for invites).** The invitee *should* see "Join Acme as
   member" — that's transparency, not a leak. The seal prevents *changing* it, not
   *viewing* it. (Confidentiality — encrypting the payload — is a separate capability we
   defer; invitations don't need it.)

## Schema

```sql
CREATE TABLE sealed_context (
	token           VARCHAR(32) PRIMARY KEY,   -- opaque, generator-minted (reuses the short-URL key generator)
	kind            VARCHAR(32) NOT NULL,      -- 'org_invite' today; extensible
	payload         JSONB NOT NULL,            -- server-trusted params, e.g. {"organization_id":"…","role":"member"}
	email           VARCHAR(255),              -- bind-to-email (NULL = open link)
	organization_id UUID REFERENCES organization(id),  -- issuing org (for listing / revoke / scoping)
	created_by      UUID REFERENCES customer(id),
	valid_until     TIMESTAMPTZ NOT NULL,
	max_uses        INT NOT NULL DEFAULT 1,
	used_count      INT NOT NULL DEFAULT 0,
	accepted_at     TIMESTAMPTZ,
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_sealed_context_org ON sealed_context(organization_id);
```

**Valid** iff `now() < valid_until AND used_count < max_uses`. **Consume** = increment
`used_count` (atomically, in the accept transaction) and set `accepted_at`. We reuse the
short-URL **machinery** (token generator, expiry, single-use counting) but keep this a
**separate type** so invariant #2 is structural — nothing routes it to `/go/:key`.

## Endpoints

| Method / path | Who | Does |
|---|---|---|
| `POST /invitations` | org **admin** (active org) | create `sealed_context(kind=org_invite, payload={org, role}, email, valid_until=now+7d, max_uses=1)`; return `{token, acceptUrl}` |
| `GET /invitations/:token` | public (by token) | **display-only**: `{organizationName, role, email, expired}` — what you're accepting; never the raw payload for mutation |
| `POST /invitations/accept` | authenticated | validate token (valid + email matches caller); `membership(caller, payload.org, payload.role)`; consume; return the org |
| `GET /organizations/:id/members` | member | list the org's memberships |
| `PATCH /organizations/:id/members/:cid` | admin | change role (guard: never demote the **last admin**) |
| `DELETE /organizations/:id/members/:cid` | admin | remove member (same last-admin guard); a member may remove **self** (leave) |
| `POST /superadmins` | superadmin | grant `platform_role(cid,'superadmin')` — solves "add more superadmins" |
| `DELETE /superadmins/:cid` | superadmin | revoke (guard: never remove the **last superadmin**) |

Gating reuses PR 1's helpers (`requireActiveOrg`, `IsOrgAdmin`, `requireSuperadmin`).

## Accept flow (new *and* existing users)

```
admin: POST /invitations {email, role}
   └─ sealed_context row + acceptUrl  ──►  (delivered: copy-link or email)

invitee opens acceptUrl → invite landing page (?token=K)
   page: GET /invitations/K  →  renders "Join Acme as member", email prefilled
   invitee authenticates:
       • existing user → log in            (dev: /dev/login · prod: Cognito)
       • new user     → sign up            (creates the customer)
   page: POST /invitations/accept {token:K}
       server: token valid? caller.email == sealed.email?  →  create membership, consume
   → invitee is now in Acme; client switches active org to it
```

Accept **piggybacks on the existing register/login flow** — we just add "if a valid
invite token is present, also join the org." The only genuinely new code is the
`sealed_context` type + the three invitation endpoints + member/superadmin management.

## The link & the landing page (dogfooded)

- **The link:** for v1, `acceptUrl = /ui/invite?token=<token>` directly — the
  `sealed_context` already provides expiry + single-use, so no extra wrapper is needed.
  Wrapping it in a **short URL** for a branded, self-expiring link is optional polish
  (pure dogfooding) we can add once the core works.
- **The page:** an `invite` **landing-page template** served by the existing landing-page
  machinery; its client JS reads `?token`, calls `GET /invitations/:token` to render
  "Join *Acme* as *member*", and submits to `/invitations/accept`. This reuses the landing
  page feature exactly as intended — the dynamic, token-driven part is the client calling
  the display endpoint.

## Reuse map

| Need | Reused from | New |
|---|---|---|
| expiring, single-use handle | short-URL generator + `valid_until`/`total_limit` concepts | `sealed_context` type (resolve-only) |
| the landing page | landing-page template engine | one `invite` template |
| identity (login/signup) | dev login / Cognito register | "+ accept token" step |
| the grant (org, role) | — | `payload` + accept endpoint |

## Deferred (not PR 2)

- **Pattern B — signed/stateless tokens** (JWS/JWE in the link, no row). Add when a
  high-volume or no-revocation case appears.
- **Customer-facing sealed contexts** posting to *their own* backends (we'd become a
  signed-claims issuer — bigger trust boundary and key story).
- **Payload encryption** (confidentiality) for sensitive sealed data.
- **Email delivery** — v1 returns the link; sending it is out of scope (copy-link / manual).

## Build order

1. `sealed_context` table + `shared/service/sealedcontext` (mint, resolve-and-consume,
   with the resolve-only guarantee) — reuse the short-URL generator.
2. `shared/service/invitation` on top: `Create` (admin) + `Accept` (token → membership),
   transactional.
3. Server endpoints: `POST /invitations`, `GET /invitations/:token`,
   `POST /invitations/accept`. **(AWS Lambda mains for these new routes are a follow-up:
   they are additive new functions that also need API-Gateway routes wired in infra. The
   shared services are transport-agnostic and already AWS-ready via `adapter.AuthContext`.)**
4. Member management + superadmin-grant endpoints (last-admin / last-superadmin guards).
5. The `invite` landing-page template + wiring `/dev/login` to carry a token.
6. (Optional) wrap the accept link in a short URL; (optional) render the invite page via
   the full landing-page builder.

## Open decisions to confirm

1. **Email binding default** — bind every invite to its email (my rec), with open
   multi-use links (`email=NULL`, `max_uses>1`) as a later option?
2. **Last-admin / last-superadmin guards** — hard-block the operation (my rec) vs allow and
   warn?
3. **Link form for v1** — plain `/ui/invite?token=…` (my rec) vs short-URL-wrapped from
   the start?
4. **Invite page** — dedicated `invite` landing-page template (my rec) vs full
   landing-page-builder instance now?

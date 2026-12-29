# Authorization — PR 1 (membership-based multi-tenancy)

Status: **design agreed, implementing.** PR 2 (invitations, member management, superadmin
grant) is explicitly out of scope — see the bottom of this file.

## Model in one paragraph

A **customer** is a user. A user accesses the system **through an organization** they are a
member of. Membership is **many-to-many**: `membership(customer, organization, role)`. Roles
come in two scopes — **org roles** (`admin` / `member`) live on the membership;
**platform roles** (`superadmin`, later `support`/`billing`) live in their own
`platform_role` table because they are *not* scoped to any org (a superadmin has power over
orgs that do not exist yet). Within an org all `member`s can CRUD all resources (shared
workspace — nobody's campaigns freeze when a colleague is on PTO); `admin` additionally
manages people and org settings. `superadmin` bypasses org scoping entirely.

## Schema

```sql
customer:  DROP organization_id            -- access now comes from membership, not a single FK

CREATE TABLE platform_role (               -- platform-scoped roles
  customer_id UUID        NOT NULL REFERENCES customer(id) ON DELETE CASCADE,
  role        VARCHAR(32) NOT NULL CHECK (role IN ('superadmin')),
  PRIMARY KEY (customer_id, role)
);

CREATE TABLE membership (                   -- org-scoped roles (m2m access source of truth)
  customer_id     UUID NOT NULL REFERENCES customer(id)     ON DELETE CASCADE,
  organization_id UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
  role            VARCHAR(16) NOT NULL CHECK (role IN ('admin','member')),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (customer_id, organization_id)
);

shorturl:  ADD organization_id UUID REFERENCES organization(id)   -- uniform org scoping
```

`platform_role` and `membership` are the same shape minus the `organization_id` column —
that column *is* the scope difference, made explicit instead of hidden in a NULL or a
sentinel org. `viewer` is intentionally omitted until read-only is actually wired (a
one-line `CHECK` migration later).

## Flows

- **Register** (`aws/user/created`, `/dev/login`): create the `customer` only. If the email
  is in `SUPERADMIN_EMAILS`, also insert `platform_role(customer, 'superadmin')`. No org, no
  membership — a fresh user has 0 memberships.
- **Create org** (`POST /organizations`, any authenticated user): one transaction —
  `organization` + `membership(me, org, 'admin')`. This is the "0 memberships → make mine"
  path.
- **Accept invite** (PR 2): `membership(me, inviter's org, role)`.

Login UX (client-side, membership-driven): 0 memberships → prompt create; 1 → go there;
N → org dropdown; invited → accept link populates memberships.

## Active org (per request)

Carried in the **`X-Org-Id`** header.

- **Org-agnostic** endpoints (no header): list my memberships/orgs, create org, dev login,
  register.
- **Org-scoped** endpoints (header required): everything else. Middleware looks up
  `membership(principal, X-Org-Id)` → org role. **Not a member and not superadmin → 403.**

The request carries an `authz.Context{ Principal, OrgID, OrgRole }`.

## Enforcement — the optional-filter idiom

Authorization is applied **at the SQL level** (atomic — no fetch-then-check TOCTOU) using one
uniform idiom so superadmin bypass needs no separate queries and param layout stays fixed:

```sql
... AND ($N::uuid IS NULL OR <scope_column> = $N)
```

The generic CRUD binds a single `scope *uuid.UUID`:
- **superadmin → `nil`** → `$N IS NULL` is true → the predicate vanishes (full bypass).
- **otherwise → the scope value** → the row must match.

Only the **scope column + value differ per entity**; the mechanism in `crud.go` is identical.

| Entity | scope column | scope value (non-superadmin) |
|---|---|---|
| campaign / landingpage / shorturl | `organization_id` | active org |
| organization | `id` (+ membership subquery on list) | active org / my orgs |
| customer | `id` | my own id (self-service); list is superadmin-only in practice |

The **public redirect path** (`RetrieveValue` / `RetrieveValidSQL`) stays **unscoped** — it is
keyed by short code and is not owned.

### Superadmin list scope

The resource **lists** — `GET /campaigns`, `/shorturls`, `/landingpages`, `/routers` — do not use
the nil bypass by default: they bind `listScope(c)` (`shared/httpapi/list_scope.go`), which is the
**active org for a superadmin too**, so a list matches the usage meters, limits and inbox next to
it (all of which are the active org's). `?scope=all` widens a superadmin's list to every
organization (and a superadmin with no active org selected still sees every org's). A
non-superadmin asking for `scope=all` gets **403** — refused rather than silently narrowed, like
the stats' `platform=1`; any other `scope` value is 400.

Only lists change: retrieve / update / delete / moderation keep `OrgScope()`, so a superadmin still
acts on any org's item by id. The Links page's `/stats/totals` follows the same split (active org,
or `platform=1` for all orgs). In the web app the list pages show an "All organizations" switch
for superadmins (`?scope=all` in the page URL); in that view an Organization column (names from
`GET /admin/organizations`, one call) tells the orgs apart, and the plan meters are hidden since
they describe the active org only.

### Create stamps owner server-side

On create of an org-owned resource the server **overrides** `organization_id = active org` and
`customer_id = principal` — never trusting client-supplied owner fields. `customer_id` is kept
purely as *created_by* metadata; it is **not** a permission input (any member can edit any of
the org's resources).

## Principal enrichment

The `Authenticator` builds a `Principal` from the token (id, email, token roles). Middleware
then loads `platform_role` rows for the principal and merges them into `Principal.Roles`, so
`principal.HasRole("superadmin")` is the one-line platform check. The org role is resolved
separately from `membership` for the active org.

## Genesis superadmin

`SUPERADMIN_EMAILS` (comma-separated env, operator-gated). On register a matching email gets
`platform_role('superadmin')`. No self-promotion is possible (only the operator sets the env).
Granting superadmin to *others* via a protected endpoint is PR 2.

## Out of scope → PR 2

- Invitation flow (invite → accept → membership); dogfood via self-expiring short URLs.
- Member management endpoints (list / remove / change-role).
- Superadmin-grant endpoint.
- UI org switcher.
- Per-resource ACLs (deliberately deferred — org is the sharing boundary; this stays a clean
  default-allow baseline a future `resource_grant` table layers on top of).

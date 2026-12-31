# Entitlements

How lnk.by decides *what a given actor is allowed to do and how much* — short-URL
quotas, custom keys, smart routing, stats depth, etc. This is **capability**, and it is
deliberately kept **separate from billing** (what a customer pays) and from **authorization**
(who may act in an org at all — see `AUTHZ.md`).

## Why this model

The naive design stores capabilities *and* price together on a `plans` row and points an
org at a plan number. That couples two things that change for different reasons and by
different people:

- **Price** changes for billing/marketing reasons; owned by billing (eventually Stripe).
- **Capabilities** change per-tier *and* per-individual: a beta tester, a design partner, or
  the CEO's kid should get more (or less) than their plan's default — **without** being moved
  to a paid tier and charged.

So we split capability out into its own structure and make per-subject overrides first-class.

Two design rules fell out of the review that shaped this:

1. **Don't duplicate the capability columns per scope.** "Default for org", "default for
   personal user", "override for this org", "override for this member" are *not* different
   entities — they are the same thing (a bundle of capabilities) at different positions in an
   inheritance chain. One self-referential table, not one table per scope.
2. **Inherit, don't copy.** A lower level stores only the fields it overrides; everything else
   is `NULL` = "ask my parent". Changing a parent's default is instantly visible to every child
   that didn't override it — there is **no propagation job**, and an explicit grant (non-null)
   is never silently clobbered by a default change.

## The model: three concerns, three tables

| Table | Holds | Knows about the others? |
|-------|-------|-------------------------|
| `plan` | the billing SKU: `plan`, `name`, `price_cents`, `currency` | **no** |
| `entitlement` | the capability tree: a bundle of nullable capabilities + a `parent_id` | **no** |
| *(wiring)* | which default bundle a tier grants, per context | by **naming convention**, see below |

The wiring is **not** a third table. The association "tier N, in org context → its default
bundle" is encoded in the entitlement bundle's **readable primary key** (`def:org:2`). The
only coupling between code and DB is a small block of ID constants (below) mirrored by the
seed SQL — explicit and visible, in one place.

### `plan` — pure billing SKU

```sql
CREATE TABLE plan (
    plan        INT PRIMARY KEY,                 -- seeded tiers 0–3 (0 = free); new plans from 1000 up (not a rank)
    name        VARCHAR(64) NOT NULL,            -- 'Free', 'Starter', 'Pro'
    price_cents INT         NOT NULL DEFAULT 0,
    currency    VARCHAR(3)  NOT NULL DEFAULT 'USD',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

Billing owns this. It has **zero** capability columns. Since billing phase 3 it also says who owns, sees
and edits a plan (`owner_org_id`, `audience`, `editors`, `section`, `pricing`, `sort`; see `BILLING.md`).
New plans take ids from `plan_id_seq` (1000 up), so a plan id is no longer a rank; a missing plan below
1000 still clamps down to the highest platform tier below it, one from 1000 up doesn't. Prices have since moved to `plan_price` (per
currency, monthly and optional annual; see `BILLING.md`); `price_cents` / `currency` are kept, mirroring
the USD price, until a later migration drops them. Editing a plan's limits (`PUT /plans/:plan`) no
longer changes its price.

### `entitlement` — the capability tree

One row = one bundle. Every capability column is **nullable**: `NULL` means "inherit from
`parent_id`". A nullable boolean is therefore *tri-state*: `NULL` = inherit, `true` = grant,
`false` = explicitly deny.

```sql
CREATE TABLE entitlement (
    id         VARCHAR(32) PRIMARY KEY,          -- readable constant for seeds; short random for overrides
    parent_id  VARCHAR(32) REFERENCES entitlement(id) ON DELETE RESTRICT,  -- inherit from; NULL only on 'root'
    -- capabilities; NULL = inherit. Keep in sync with the resolved Entitlements struct.
    max_short_urls        INT,     -- -1 = unlimited
    custom_keys           BOOLEAN,
    max_campaigns         INT,     -- -1 = unlimited
    max_urls_per_campaign INT,     -- -1 = unlimited
    max_ttl_seconds       INT,     -- 0 = unlimited
    stats_level           INT,     -- 0 none .. 3 hourly/geo
    smart_routing         BOOLEAN,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

`VARCHAR(32)`, **not** `CHAR(16)`: a UUID string is 32–36 chars, the readable constants
(`DEFAULT_INDEPENDENT_USER`-style) exceed 16, and `CHAR` space-pads (breaks `=` comparisons).
Override rows use a 16-char random base-62 key (~95 bits, collision-free at any scale here);
seed rows use the readable constants.

### Subjects point at where their chain starts

```sql
ALTER TABLE organization ADD COLUMN entitlement_id VARCHAR(32) REFERENCES entitlement(id);
ALTER TABLE membership   ADD COLUMN entitlement_id VARCHAR(32) REFERENCES entitlement(id);
ALTER TABLE customer     ADD COLUMN entitlement_id VARCHAR(32) REFERENCES entitlement(id);
ALTER TABLE customer     ADD COLUMN plan INT NOT NULL DEFAULT 0;   -- personal billing tier (org already has `plan`)
```

`organization.plan` / `customer.plan` remain the **billing** pointer (which tier). The
`entitlement_id` columns point at the subject's own override bundle.

## Seed rows (the "magic" rows)

These are system-owned fixtures — the roots of the forest. Their IDs are **the** coupling
between code and DB.

```
root                 parent = NULL   every column NON-NULL — the absolute floor, guarantees
                                     resolution always terminates in a concrete value
anon                 parent = root   anonymous / logged-out floor
def:org:<N>          parent = root   default bundle an org on plan N receives
def:usr:<N>          parent = root   default bundle an independent (org-less) user on plan N receives
```

Count = `2` singletons + `2 × (#plans)`. `def:org:N` and `def:usr:N` may point at the **same
row** when an org and a solo user on tier N get identical capabilities — the split is allowed,
not required.

Code constants (one file, mirrored by the seed SQL):

```go
const (
    EntRoot = "root"
    EntAnon = "anonymous"
)
func OrgDefault(plan int) string      { return fmt.Sprintf("def:org:%d", plan) }
func PersonalDefault(plan int) string { return fmt.Sprintf("def:usr:%d", plan) }
```

**Integrity guards** (because the tier→default link is a naming contract, not an FK):

- **Startup healthcheck**: assert `root`, `anon`, and `def:org:N`/`def:usr:N` for every `plan`
  row exist and `root` is fully populated. Fail fast on a bad deploy.
- **`/plans` create is transactional**: minting tier N also inserts `def:org:N` + `def:usr:N`.
  The seed SQL covers initial tiers; the service covers runtime-created ones.
- `ON DELETE RESTRICT` on `parent_id` + subject FKs: a referenced bundle can't be dropped.

## Provisioning (who gets which bundle, when)

Every org and every customer gets its **own (initially empty) override bundle** at creation,
so resolution always just follows FKs — no "compute the id from the plan at read time" branch.

- **Org created** on plan P → insert `entitlement{id: rnd, parent: def:org:P}`; set
  `organization.entitlement_id`.
- **Customer created** on plan P → insert `entitlement{id: rnd, parent: def:usr:P}`; set
  `customer.entitlement_id`.
- **Member override** (per org+user) is created **lazily**, only when an admin first sets one:
  `entitlement{id: rnd, parent: <org's bundle>}`; set `membership.entitlement_id`.
- **Plan change** (billing) → `UPDATE` the subject's bundle `parent_id` to the new
  `def:org:P'` / `def:usr:P'`, and set `organization.plan` / `customer.plan`. One update; every
  inherited value follows; explicit overrides on that bundle are untouched.

## Resolution

Pick the **start** bundle by context, then walk `parent_id` to the root, taking the first
non-null value per column:

| Context | Start bundle |
|---------|-------------|
| anonymous | `anon` |
| personal (org-less request) | `customer.entitlement_id` |
| org request | `membership.entitlement_id` ?? `organization.entitlement_id` |

```sql
WITH RECURSIVE chain(id, parent_id, depth, <cols...>) AS (
    SELECT e.*, 0 FROM entitlement e WHERE id = $start
  UNION ALL
    SELECT e.*, c.depth + 1 FROM entitlement e JOIN chain c ON e.id = c.parent_id
    WHERE c.depth < 16                              -- cycle/runaway guard
)
SELECT
  (SELECT custom_keys    FROM chain WHERE custom_keys    IS NOT NULL ORDER BY depth LIMIT 1),
  (SELECT max_short_urls FROM chain WHERE max_short_urls IS NOT NULL ORDER BY depth LIMIT 1),
  ... -- one line per capability
;
```

`ORDER BY depth` makes the nearest (most specific) non-null win. Because `root` is fully
populated, every column resolves. The resolved shape is the existing `Entitlements` struct
(unchanged public surface), so enforcement call sites don't change their *usage*, only how the
struct is obtained: `entitlement.Resolve(ctx, authzContext)` instead of `entitlement.For(plan)`.

## Authorization — who may manage what

Capability management is itself gated (see `AUTHZ.md` guards):

| Actor | May edit |
|-------|----------|
| **Superadmin** | everything: `plan` catalog, seed bundles (`root`/`anon`/`def:*`), any org/member/personal override — including granting **above** a plan (comps, beta testers). |
| **Org admin** | the **override bundles of their org's members** only. Values are **capped at the org's effective entitlement** — an admin may *restrict* a member or distribute what the org already has, but may **not** grant a member more than the org pays for (that would be revenue leakage). |
| **Member / user** | nothing — read-only view of their own effective entitlements. |

The cap is the key rule: `set-member-override` validates each numeric field `<=` the org's
effective value and each feature flag is only grantable if the org's effective flag is on.
Superadmin bypasses the cap. Org-level and seed-level edits are **superadmin-only** (that is
where "give this org more than its plan" lives).

## API

Resolved/effective (read):

- `GET /me/entitlements` → caller's effective bundle (personal or current org, per `X-Org-Id`).
- `GET /organizations/:id/entitlements` → org effective + its override bundle *(org member; override edit superadmin-only)*.
- `GET /organizations/:id/members/:cid/entitlements` → member effective + override *(org admin)*.

Catalog (superadmin):

- `GET /plans` · `POST /plans` · `PUT /plans/:plan` · `DELETE /plans/:plan` — billing SKUs;
  create/delete also mint/guard the `def:org:N` + `def:usr:N` bundles.

Bundle edits (write a sparse set of capability values; `null` clears an override → re-inherit):

- `PUT /entitlements/:id` — generic bundle editor for seed/default bundles *(superadmin)*.
- `PUT /organizations/:id/entitlements` — org override *(superadmin)*.
- `PUT /organizations/:id/members/:cid/entitlements` — member override *(org admin, capped)*.
- `PUT /customers/:id/entitlements` — personal override *(superadmin)*.

Every write validates against `ErrValidation` (ranges) and, for org-admin writes, the cap.

## UI

- **Superadmin → "Plans & Entitlements"**: the `plan` catalog (name/price) beside each tier's
  two default bundles (`def:org:N`, `def:usr:N`) as editable capability grids; plus the
  `root`/`anon` floors. This is where the plan↔capability relationship is visible and edited.
- **Superadmin → Organization detail**: the org's override bundle (grant an org above its plan).
- **Org admin → Members**: per-member capability grid, each field a tri-state control
  (**Inherit** / override value), disabled/clamped at the org's effective ceiling.
- Each grid shows **effective value + provenance** (which level set it) so "why does this
  member have X?" is answerable at a glance.

The grid reuses the existing field-editor patterns; the tri-state (inherit vs override) maps
directly to nullable columns.

## Migration from today's `plans`

Current state: a single `plans` table carrying capability columns **and** price; `entitlement.For`
reads it; `organization.plan` selects the row.

Migration `0007_entitlement_tree.sql` (idempotent, transactional):

1. Create `plan`, `entitlement`; add `entitlement_id` to org/membership/customer and `plan` to customer.
2. Seed `root` (fully populated floor) and `anon`.
3. For each existing `plans` row N: insert `plan(N, name, price, currency)` and
   `def:org:N` + `def:usr:N` bundles copying N's capability values (parent `root`).
4. Backfill an override bundle for every existing organization (`parent def:org:<its plan>`)
   and customer (`parent def:usr:0`), setting their `entitlement_id`.
5. Leave the old `plans` table in place until the code cutover lands, then drop it in a
   follow-up migration.
   Done in `0062_schema_drift_cleanup.sql`, which also drops the unused `entitlement.max_organizations`
   column and `valid_statuses` type and adds the `updated_at` triggers on `organization` and
   `landingpage` that `create.sql` has but no migration added.

`create.sql` (fresh DBs) is updated to the new schema + seeds directly.

## Capability fields

The tree started with `max_short_urls, custom_keys, max_campaigns, max_urls_per_campaign,
max_ttl_seconds, stats_level, smart_routing`. A later pass added fields for features built after
the set was frozen (migration 0021):

| Field | Kind | Scope | Enforced at |
|-------|------|-------|-------------|
| `max_seats` | int | org | invite create (members + pending ≤ cap) |
| `max_owned_organizations` | int | **per-user** | org create (`ForCustomer`) |
| `max_landing_pages` | int | org | page create |
| `max_routers` | int | org | router create |
| `max_brand_protections` | int | org | protection request |
| `custom_qr` | bool | org | QR save (only when a logo is embedded) |
| `form_relay` | bool | org | form submit: deliver the answers to the page's Submit URL (stored only when unentitled; docs/NOTIFICATIONS.md) |
| `brand_protection` | bool | org | protection request |
| `max_blocked_attempts` | int | org | flagged URL creation (auto-block past it; migration 0024) |
| `max_qr_codes_per_link` | int | org | QR code create (`POST /shorturls/:id/qrcodes`; migration 0032) |
| `custom_qr_refs` | bool | org | QR code create: choose the ref, or derive it from the name; without it refs are `qr`, `qr-2`, … (migration 0033) |
| `max_api_tokens` | int | org | API token create (`POST /apitokens`); 0 also disables existing tokens (migration 0034, docs/API_TOKENS.md) |
| `api_token_ttls` | text | org | API token create: the lifetimes offered, comma-separated `<n>h` / `<n>d` / `never`, first = default (paid `30d,90d,365d,never`; floor `30d,90d,365d`; migration 0034, re-runnable) |
| `max_notification_subscriptions` | int | org | notification subscription create (`POST /notifications/subscriptions`); Free 1, Starter 5, Pro 25, Enterprise -1, anonymous 0 (migration 0043, docs/NOTIFICATIONS.md) |
| `qr_stats` | bool | org | `/stats/summary` and the links export: QR scans vs link clicks and scans per QR code, per day, also below `stats_level` 3 (hours still need 3), so QR statistics can be sold on their own (migration 0036) |
| `city_stats` | bool | org | the Cities breakdown (`dims.city` in `/stats/summary`, city rows in the export, `byCity` per link), at any `stats_level`; a city filter or series without it is a 403. Off on Free and Starter, on for Pro and Enterprise (migration 0067, docs/ANALYTICS.md "Cities") |
| `link_passwords` | bool | org | setting or changing a short link's password on create/update (removing one never is; links protected before a downgrade stay protected). Off on Free, on from Starter (migration 0041, docs/LINK_PASSWORD.md) |
| `stats_history_days` | int | org | `GET /stats/summary` clamps `from`; the daily purge deletes older stats (+30 days grace; migration 0032) |
| `audit_days` | int | org | `GET /organizations/:id/audit`: how many days back the org's admins see (0 = no audit view, -1 = unlimited; Free 0, Starter 30, Pro 365, Enterprise -1; superadmins always see everything; migration 0044, docs/AUDIT.md) |
| `max_upload_mb` | int | org | every upload (`POST /images`, `POST /shorturls/:id/preview/image`, `POST /uploads`): the largest file, MB, checked before the body is read (413); 1..100, the platform ceiling. Free 10, Starter 25, Pro 50, Enterprise 100 (migration 0049, docs/UPLOADS.md) |
| `storage_mb` | int | org | every upload: the total stored size of the organization's uploads, MB (413 when full; -1 = unlimited). Free 100, Starter 1024, Pro 10240, Enterprise -1 (migration 0049, docs/UPLOADS.md) |
| `assistant_questions_monthly` | int | org | `POST /assistant/ask`: AI assistant questions per calendar month (UTC), counted in `assistant_usage`; 0 = not available, -1 = unlimited. Free 0, Starter 0, Pro 200, Enterprise 2000; composable 0/200/1000/2000/unlimited; Referral bonus +50 per 10 paying friends (migration 0064, docs/HELP_ASSISTANT.md) |
| `conversions_monthly` | int | org | `POST /track/*`: conversions (leads, sales, refunds) per calendar month (UTC), counted in `conversion_usage`; 0 = conversion tracking not available (also gates turning it on, publishable keys and the report), -1 = unlimited. Placeholders: Free 0, Starter 1000, Pro 25000, Enterprise -1; composable 0/1000/10000/100000/unlimited (migration 0068, docs/CONVERSIONS.md) |
| `max_monitored_hosts` | int | org | `POST /monitoring/hosts`: hosts whose links are health-checked, with failover to backups (docs/LINK_HEALTH.md); 0 = none, -1 = unlimited. Free 0, Starter 3, Pro 10, Enterprise 50; composable 0/10/25/50; Referral bonus +1 per active paying friend, ceiling 10 (migration 0069) |
| `health_check_minutes` | int | org | how often a monitored host is checked, minutes (lower = more; URLs every 4×); default 60. Free 60, Starter 15, Pro 5, Enterprise 1; composable 60/15/5/1 (feature kind `minutes`, migration 0069) |

The analytics fields are described in `docs/ANALYTICS.md`. Their seed values (Free 1 QR code / 30 days,
Starter 5 / 365, Pro 25 / 730, Enterprise unlimited) are placeholders until pricing is settled.

`stats_level` is now enforced **server-side** (`gateStats` and `stats.Summarize` strip detail above the plan: 1 totals, 2 +days, 3 +hours and breakdowns), closing
the earlier UI-only (fail-open) gate. `max_ttl_seconds` is still carried but unenforced.

## Additive grants

Overrides **replace** values; `entitlement_grant` rows **add** to whatever the chain resolves to and survive
plan changes (Referral bonus, referral milestones, superadmin comps). Only `ForOrg` / `ForMember` apply them
(a member's explicit override wins); `For(plan)`, the catalog and billing never see them. The resolved
`Entitlements` carries `bonus` / `bonusFlags` for display. Unlimited stays unlimited. See `REFERRALS.md`,
"The additive grant layer"; code `shared/service/entitlement/grants.go`.

## Status

Implemented on branch `feature/entitlement-hierarchy`: schema/migrations (0020, 0021) → the
`entitlement` service (resolve + catalog CRUD + per-subject override CRUD + provisioning) → the
enforcement call sites → the HTTP API (effective + org/member/personal/seed overrides) → the
frontend (PlanAdmin tiers + defaults/floors editor, per-member and org override editors, the
comp-an-individual-user panel). Billing (Stripe) remains out of scope; `plan` is the seam it will
eventually write. A follow-up migration will drop the legacy `plans` table.

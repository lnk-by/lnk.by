# Referrals ("friend brings friend")

Status: **design only** — no code, no migrations yet.

A user invites someone to lnk.by. When the invited person starts **paying**, the inviter's organization
gets a **Referral bonus**: fixed extra capacity (e.g. +100 short links) on top of whatever its plan gives.
The bonus lasts while the invited account keeps paying, up to a cap.

Read first: `ENTITLEMENTS.md` (what a plan grants), `BILLING.md` (what it costs), `INVITATIONS.md`
(sealed-context invitations). This document adds one new layer to entitlements (**additive grants**), one
new kind of invitation (**platform invite**), and the rules that decide when a referral earns a bonus.

## Goals

1. **One invitation mechanism**, organization optional: "invite to my organization" (exists today) or
   "invite to lnk.by" (new). Plus a **personal referral link** per user.
2. The bonus is granted **when the invited account starts paying**, after a **hold**, as **fixed extra
   capacity** added to the resolved entitlements. It survives the inviter's plan changes.
3. **Configurable like entitlements**: superadmins edit the bonus per plan, with inheritance; nothing hardcoded.
4. **A fake account must cost more than it earns.** Each referral's bonus is worth (by `feature_price`)
   much less than the invited account pays.
5. **Stop the obvious abuse** (`john@gmail.com` inviting `john+1@gmail.com`) without blocking anybody's
   sign-up, and make the less obvious abuse unprofitable.

Not goals: cash payouts or revenue share (an affiliate program, later), discounts for the invited person
(open question), referral contests or leaderboards.

## Naming

Considered: *invite bonus* (confusing: organization invites earn nothing), *bring-a-friend bonus* (friendly
but long, awkward in code), *referral reward*. **Chosen: "Referral bonus"** — the industry term, and "bonus"
says "extra, on top", not a discount.

| Where | Name |
|-------|------|
| UI | **Referral bonus**; the page is **Invite friends** |
| Config bundle table / API | `referral_bonus` · `/referral-bonus` |
| One invitation-to-payment record | `referral` · `/referrals` |
| The additive layer (generic, also for superadmin comps) | `entitlement_grant` · `/organizations/:id/grants` |

## Terms

| Term | Meaning |
|------|---------|
| **Referrer** | The user who sent the invite or owns the referral link. |
| **Bonus organization** | The organization that receives the bonus: one where the referrer is an admin, chosen when inviting (default: the active organization). |
| **Invitee** | The person invited; becomes a *new* account when they sign up. |
| **Platform invite** | An email-bound, single-use invitation with no organization: "join lnk.by". |
| **Referral link** | A user's personal, multi-use link (`…/signup?ref=CODE`). |
| **Qualifying payment** | The first succeeded payment of a paid subscription, made by the invitee, for an organization where the invitee is an admin, that isn't the bonus organization and has no referrer in it, of at least the minimum amount. |
| **Hold** | Days between the qualifying payment and the bonus becoming active (default 30). |
| **Grant** | One row of extra capacity on one organization: `+100 max_short_urls`, or `custom_keys = true`. |
| **Cap** | The most referrals that can have an active bonus at once, per bonus organization. |

## Decisions in short

- Only **platform** invites and referral-link sign-ups can earn a bonus. Hiring someone into your own
  organization brings no new paying customer. A member invited into an organization pays nothing: the
  organization is the billing account and `max_seats` counts members + pending invites (already so).
- Seats stay composer steps; no per-seat pricing. Seats are **not** a bonus by default (see *Rewardable capabilities*).
- A referral link **is** offered, in addition to email invites. Reason: people share links in chats,
  posts and newsletters, where an email-bound invite is useless; email-only would also push users to send
  lots of invite emails from our domain (spam risk). The link is safe because every check happens at
  payment time, not at click time. The link is itself a lnk.by short link, so the user sees its clicks.
- **One referral per invitee, ever** (first invite accepted / first link used wins).

## User flows

### 1. Referrer invites

```
Invite friends page
 ├─ copy my referral link  …/signup?ref=K7P2QX          (multi-use, one per user, rotatable)
 └─ send by email: {email, bonus org}  → POST /invitations {email, scope: "platform", bonusOrgId}
        └─ sealed_context(kind=platform_invite, email, payload={referrer, bonusOrg}, ttl 30d, max_uses 1)
           + referral(status=invited)
           + email "Alice invites you to lnk.by"   (fixed template, no free text; 20 per user per day)
```

Only admins of the bonus organization may name it, because the bonus changes that organization's limits.
A user who admins no organization may still share a link, but nothing is earned (open question).

### 2. Invitee signs up

- Opens the invite (`/ui/invite?token=…`) or the referral link (`/signup?ref=…`; the code is kept in
  `localStorage` for 30 days so "look around first, sign up tomorrow" still counts).
- Signs up by email+password or social login. The token/code travels with `POST /auth/signup` or in the
  OAuth `state`. Only **new** accounts: an existing user who opens a platform invite is told "you already
  have an account" and the referral becomes *not eligible*.
- After the email is verified, `referral.status = signed_up` and the eligibility checks (see *Abuse*) run.
  A failed check never blocks the sign-up; the referral is just marked *not eligible* with a reason.

### 3. Invitee pays → hold → active

```
billing.paid() — kind=initial, payment.created_by = invitee     (same transaction)
   └─ referral.OnPayment(tx, payment)
        qualifies?  → status=on_hold, hold_until = now + hold_days, paying_org_id, first_payment_id
        not?        → stays signed_up (e.g. below minimum) or not_eligible(reason)

referral loop (hourly, like RunRenewalLoop)
   on_hold and hold_until passed:
     invitee's subscription still live, payment not refunded?
       slot free under cap  → create grants (status active), status=active, notify referrer
       cap reached          → status=waiting
     otherwise              → not_eligible(reason)
```

### 4. Invitee stops paying → suspended

- Cancel at end of period: nothing changes until the subscription really ends (they paid for the period).
- Past due: the bonus stays during billing's retries (up to 7 days), which is the grace period.
- Subscription ends (`canceled`, moved to Free): grants → `suspended`, `referral.status = suspended`, the
  slot is freed (the oldest *waiting* referral of that organization is activated).
- Pays again within **90 days** (any qualifying organization of the invitee): active again, no new hold,
  if a slot is free (else *waiting*). After 90 days suspended → `ended`.

### Referral statuses

| Status | Meaning | Shown to referrer as |
|--------|---------|----------------------|
| `invited` | email invite sent, not accepted | Invited |
| `signed_up` | new account, not paying yet | Signed up |
| `on_hold` | qualifying payment, hold running | Paying — bonus in 12 days |
| `active` | grants active | Active: +100 links, +5 pages |
| `waiting` | qualified, but the cap is reached | Waiting for a free slot |
| `suspended` | invitee stopped paying (≤ 90 days) | Paused — friend's plan ended |
| `ended` | suspended for over 90 days, or the bonus org was deleted | Ended |
| `not_eligible` | a check failed (`reason`) | Doesn't qualify — *plain reason* |
| `revoked` | refund, chargeback, invitee blocked/deleted, superadmin | Removed |
| `expired` / `canceled` | invite expired / withdrawn | Expired / Canceled |

## The additive grant layer

**Why a new layer.** Entitlement overrides **replace** values: an override of `max_short_urls = 1100`
freezes the organization at 1,100 even after it upgrades to a 10,000-link plan. A bonus must be *added* to
whatever the plan and overrides resolve to, and must survive plan changes. So grants are separate rows,
summed on top of resolution.

```sql
CREATE TABLE entitlement_grant (
    id          UUID PRIMARY KEY,
    org_id      UUID NOT NULL REFERENCES organization ON DELETE CASCADE,  -- the subject (bonus organization)
    feature     VARCHAR(64) NOT NULL,      -- entitlement column: 'max_short_urls', 'custom_keys', …
    delta       INT,                       -- numeric capabilities: added amount (> 0)
    flag        BOOLEAN,                   -- boolean capabilities: true = grant
    source_kind VARCHAR(16) NOT NULL CHECK (source_kind IN ('referral', 'referral_milestone', 'superadmin')),
    source_id   UUID,                      -- referral.id; NULL for superadmin / milestone
    status      VARCHAR(10) NOT NULL CHECK (status IN ('active', 'suspended', 'ended', 'revoked')),
    valid_until TIMESTAMPTZ,               -- NULL = while the source holds (superadmin grants may expire)
    note        TEXT,                      -- superadmin only, never shown to the customer
    created_by  UUID,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((delta IS NULL) <> (flag IS NULL))
);
CREATE INDEX idx_entitlement_grant_org ON entitlement_grant (org_id) WHERE status = 'active';
```

Each grant stores its own `delta` (a snapshot of the config at grant time), so later config edits never
change granted bonuses (see *Grandfathering*). A side benefit: superadmins get **additive comps**
("+2,000 links for 3 months") that, unlike overrides, survive an upgrade.

### Resolution change

```
effective(org)[f] = base[f]                                  -- today's chain: overrides → def:org:N → root
                  + Σ active grants(org, f).delta            -- numeric
                  clamped to referral.ceiling[f]             -- safety net, see below
  if base[f] = -1 → -1                                       -- unlimited stays unlimited
effective(org)[b] = base[b] OR any active grant(org, b).flag -- booleans; an explicit false override is…
                                                             -- …still lifted (a grant is an explicit gift)
```

```sql
SELECT feature, SUM(delta) AS delta, bool_or(flag) AS flag
  FROM entitlement_grant
 WHERE org_id = $1 AND status = 'active' AND (valid_until IS NULL OR valid_until > now())
 GROUP BY feature;
```

- **Where it applies**: `ForOrg` and `ForMember` only. `ResolveIn(bundle)`, `For(plan)`, `List()` and the
  plan catalog are unchanged, so **billing never sees bonuses**: the composer's *Customize* and plan
  comparisons read plan bundles, and a bonus can't leak into a paid plan.
- **Members**: grants add to a member's value only when it is inherited from the organization. A member
  override that sets an explicit value (a deliberate restriction by an admin) wins as today. The resolve
  query returns the winning `depth` per column, which tells the two apart. The admin's cap on member
  overrides uses the organization's effective value, bonus included.
- **Cap** is enforced when a grant is activated (slots), not at read time. The read-time **ceiling** is a
  per-feature hard limit (`referral_bonus` `default` row, below) that protects against bugs and manual
  mistakes; it should never bite in normal use.
- **Shape**: `Entitlements` keeps its fields (now including bonuses, so enforcement call sites don't
  change) and gains `bonus map[string]int` and `bonusFlags []string` for display. Base = effective − bonus.
- **Cost**: one extra indexed query per resolution (small; can be folded into the resolve SQL as a CTE).
- **Over-limit after a bonus ends**: nothing is deleted; creating new items is refused until usage drops
  — the same as a downgrade today.

## Referral bonus configuration

A small inheritance tree like `entitlement`: a `default` row plus optional per-plan rows (`plan:<N>`, the
**referrer's** organization plan). NULL = inherit from `default`. Columns mirror entitlement column names.

```sql
CREATE TABLE referral_bonus (
    id            VARCHAR(32) PRIMARY KEY,     -- 'default' | 'plan:<N>'
    parent_id     VARCHAR(32) REFERENCES referral_bonus(id),  -- 'default'; NULL only on 'default'
    enabled       BOOLEAN,     -- may an org on this plan earn bonuses at all
    max_referrals INT,         -- cap: referrals with an active bonus at once, per bonus org
    hold_days     INT,
    -- per-referral deltas; 0 = none
    max_short_urls INT, max_landing_pages INT, max_campaigns INT, max_routers INT,
    max_notification_subscriptions INT,
    -- boolean milestones: granted while the org has ≥ N active referrals; 0 = never
    custom_keys_at INT, custom_qr_at INT, qr_stats_at INT, link_passwords_at INT,
    -- 'default' row only: read-time ceiling per numeric feature (JSON {feature: max total bonus})
    ceiling        JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

Platform settings (System settings, `shared/service/settings`):

| Key | Default | Meaning |
|-----|---------|---------|
| `referral.enabled` | `off` | global switch; **stays off in production until a real payment provider is live** |
| `referral.min_payment` | `USD:900` | minimum qualifying payment, monthly equivalent, per currency (annual ÷ 12) |
| `referral.max_value_percent` | `25` | the config editor refuses a bundle whose per-referral value exceeds this share of the minimum payment |
| `referral.resume_window` | `2160h` (90 d) | suspended → ended |
| `referral.invite_ttl` | `720h` (30 d) | platform invite lifetime |
| `referral.invites_per_day` | `20` | email invites per user per day |
| `referral.max_per_month` | `5` | qualifying referrals per bonus org per month before the rest go to superadmin review |
| `referral.extra_disposable_domains` / `referral.extra_free_mail_domains` | empty | additions to the built-in lists |

**Keyed by the referrer's plan, not by what the invitee buys** (recommendation): the referrer's plan
decides what extra capacity is *meaningful* (+100 links matters on Starter, not on Pro), and one key keeps
the editor and the value check simple. The invitee's purchase only has to clear `min_payment`. Scaling the
bonus with the invitee's plan (a Pro invitee earns more) is an open question.

A referrer on a composed/special plan (id ≥ 1000) without its own row uses `default`.

### Proposed default numbers

Grounded in the seed plans (Free $0: 25 links / 3 pages / 1 campaign; Starter $9: 500 / 25 / 10;
Pro $29: 10,000 / 250 / 100; Enterprise $99: unlimited) and the seeded `feature_price` steps.

| Referrer plan | Per paying referral | Milestone | Cap | Max total bonus | Value per referral* |
|---------------|--------------------|-----------|-----|-----------------|--------------------|
| Free (`plan:0`) | +50 links, +2 landing pages | custom keys at 3 active referrals | 10 | +500 links, +20 pages | ≈ $0.50 (+$0.67 for custom keys) |
| Starter (`plan:1`) and `default` | +100 links, +5 pages, +1 campaign | — | 10 | +1,000 links, +50 pages, +10 campaigns | ≈ $1.19 |
| Pro (`plan:2`) | +1,000 links, +25 pages, +5 campaigns | — | 10 | +10,000 links, +250 pages, +50 campaigns | ≈ $1.50 |
| Enterprise (`plan:3`) | disabled (everything unlimited) | — | — | — | — |

Hold 30 days for all. Minimum qualifying payment: **$9/month equivalent** (the Starter price).
`ceiling` (safety net): 20,000 links, 500 pages, 100 campaigns.

\* **How the value is computed** (shown live in the config editor): for each delta, the per-unit price of
the `feature_price` step the referrer's plan value sits on (the dearer of the two adjacent steps), times
the delta. Links: 25→500 costs $3 for 475 = $0.0063/link; 500→10,000 costs $9 for 9,500 = $0.00095/link.
Pages: 3→25 = $0.091/page; 25→250 = $0.018/page. Campaigns: 1→10 = $0.11; 10→100 = $0.022. Custom keys
$2/month, spread over the 3 referrals that unlock it.

Why these numbers:

- **Every referral is worth at most ~17 % of the cheapest qualifying payment** ($1.50 of $9). Even at the
  cap, a Pro organization's +10,000 links (≈ $28 if bought as the unlimited step) cost the fraudster 10 ×
  $9 = $90/month in fake subscriptions. Fake accounts never pay off; buying capacity is always cheaper.
- **Meaningful to the referrer**: +50 links triples a Free organization; +100 is +20 % on Starter;
  +1,000 is +10 % on Pro. Ten referrals roughly double a Starter's links and turn Free into "almost Starter"
  — earned by bringing ten paying customers, which is a good deal for lnk.by.
- **Free referrers are eligible** (with smaller deltas): they are the users most motivated by extra
  capacity and the bonus is paid for by the invitee's money. A milestone flag (custom keys) gives Free
  users a taste of a paid feature, which tends to convert.
- **Cap 10**: beyond ten paying referrals someone is an affiliate, not a friend; that deserves a
  different program (cash, later), and the cap bounds our exposure.
- Values are configuration: change them in the editor, no deploy.

### Rewardable capabilities

| Capability | Default | Why |
|-----------|---------|-----|
| `max_short_urls`, `max_landing_pages`, `max_campaigns` | **yes** | org-wide counters; easy to understand, easy to undo (stop creating) |
| `max_routers`, `max_notification_subscriptions` | configurable, 0 | same kind, less universal |
| `custom_keys`, `custom_qr`, `qr_stats`, `link_passwords` | milestone, only custom keys on Free | features, not amounts; on/off by active-referral count |
| `max_seats` | **no** (configurable) | seats are what teams pay for, and members already pay nothing; a seat bonus would turn referrals into free hiring |
| `max_owned_organizations` | **no** | per-user; more Free organizations is exactly the abuse we fight |
| `max_qr_codes_per_link`, `max_urls_per_campaign` | no | per-item limits; "+1 per link" is confusing |
| `stats_history_days`, `audit_days`, `max_visitor_period_days` | no | retention: revoking them would mean purging data |
| `max_api_tokens`, `api_token_ttls`, `stats_level`, … | no | access levels, not capacity |

## Referral records and invitation changes

```sql
-- invitations: organization becomes optional; two new sealed_context kinds
--   platform_invite : email-bound, max_uses 1, payload {referrer_id, bonus_org_id}
--   referral_link   : email NULL, max_uses NULL (unlimited), one live per user, payload {referrer_id, bonus_org_id}
ALTER TABLE sealed_context ALTER COLUMN max_uses DROP NOT NULL;   -- NULL = unlimited (referral links)

CREATE TABLE referral (
    id                  UUID PRIMARY KEY,
    referrer_id         UUID REFERENCES customer ON DELETE SET NULL,      -- history survives
    bonus_org_id        UUID REFERENCES organization ON DELETE SET NULL,
    source              VARCHAR(8) NOT NULL CHECK (source IN ('invite', 'link')),
    token               VARCHAR(32),               -- the sealed_context it came from
    invitee_email       VARCHAR(255),              -- as typed (invite) or as signed up (link)
    invitee_email_norm  VARCHAR(255),
    invitee_id          UUID UNIQUE REFERENCES customer ON DELETE SET NULL,  -- one referral per invitee, ever
    status              VARCHAR(12) NOT NULL,      -- see Referral statuses
    reason              VARCHAR(32),               -- not_eligible / revoked: self, existing_account, colleague,
                                                   -- disposable, refunded, chargeback, invitee_blocked, review, …
    paying_org_id       UUID,                      -- no FK: history
    first_payment_id    UUID,
    bonus_id            VARCHAR(32),               -- referral_bonus row used
    signed_up_at TIMESTAMPTZ, qualified_at TIMESTAMPTZ, hold_until TIMESTAMPTZ,
    activated_at TIMESTAMPTZ, suspended_at TIMESTAMPTZ, ended_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_referral_bonus_org ON referral (bonus_org_id, status);
CREATE INDEX idx_referral_referrer  ON referral (referrer_id, created_at DESC);
CREATE INDEX idx_referral_due       ON referral (hold_until) WHERE status = 'on_hold';
```

- `invitation.Create` gains a `scope`: `organization` (today: org + role, kind `org_invite`) or `platform`.
  `Describe` shows "Alice invites you to lnk.by"; `Accept` for a platform invite only links the new
  account to the referral (no membership).
- Several people may invite the same address; the first accepted wins, the others become `canceled`
  ("joined through another invitation").
- An org invite never earns, even if the person later creates their own organization and pays.
- Precedence: an email invite beats a referral link in the same browser (explicit beats ambient).

## Email normalization

Store the email **exactly as typed**; add a hidden normalized copy used only for comparisons.

```sql
ALTER TABLE customer ADD COLUMN email_norm VARCHAR(255);
CREATE INDEX idx_customer_email_norm ON customer (email_norm);   -- NOT unique: existing accounts may collide
```

Rules (`shared/service/emailnorm`, mirrored by an `IMMUTABLE` SQL function `email_normalize(text)` used
for the backfill; a test asserts both give the same result on a fixture list):

1. trim, lowercase the whole address (punycode domains stay punycode);
2. `googlemail.com` → `gmail.com`;
3. drop everything from the first `+` in the local part, for **all** domains;
4. drop dots in the local part for `gmail.com` only.

`John.Smith+promo@GoogleMail.com` → `johnsmith@gmail.com`; `j.smith+x@acme.com` → `j.smith@acme.com`.

- Set on every write of `customer.email`: local sign-up, social login (`tenant.RegisterCustomer`),
  code login, dev login, superadmin edits; backfilled for all existing rows (all statuses: deleted and
  cancelled accounts count as "existing" too).
- The existing unique index on `lower(email)` stays as is. Normalization **never blocks** sign-up or
  login; "good guys" see their address untouched, abusers see that `+1` doesn't create a new person for
  referrals.

## Abuse

Checks run at **verified sign-up** (cheap ones) and again at **qualifying payment**. None blocks the
sign-up. A failed check sets `not_eligible` + `reason`.

| Check | When | Result |
|-------|------|--------|
| invitee `email_norm` = referrer's `email_norm` | sign-up | not eligible: `self` |
| invitee `email_norm` matches any other account (any status) created earlier | sign-up | not eligible: `existing_account` |
| same company domain as the referrer (not a free-mail domain) | sign-up | not eligible: `colleague` — "invite them to your organization instead" |
| disposable-email domain (built-in list, e.g. the CC0 `disposable-email-domains` list, refreshed per release, + setting) | sign-up | not eligible: `disposable` |
| payment not by the invitee, or for the bonus org, or for an org that has the referrer as a member | payment | doesn't qualify (stays `signed_up`) |
| below `referral.min_payment` | payment | doesn't qualify yet (a later bigger payment may) |
| refunded / charged back during hold | hold end | not eligible: `refunded` |
| refund or chargeback after activation | event | revoked (chargeback also flags the bonus org for review) |
| invitee blocked or deleted | event | revoked: `invitee_blocked` |
| more than `referral.max_per_month` qualifying in a month for one bonus org | payment | `on_hold` with `reason = review`: a superadmin approves or rejects |
| same sign-up IP / device as the referrer | sign-up | flag only (offices and mobile NAT share IPs); shown in review |
| same payment-card fingerprint as any payment of the bonus org (real provider only: e.g. Stripe `card.fingerprint`) | payment | not eligible: `same_payer` |

**What the referrer is told.** Plain, short reasons for `self`, `colleague`, `disposable`, refunds and
"friend's plan ended". For `existing_account` only "Doesn't qualify — referrals count for people new to
lnk.by", so the page can't be used to test whether an address has an account. (The leak is small anyway:
the check runs after a *verified* sign-up, which needs the mailbox.)

**Why the rest is unprofitable.** A fake referral needs a verified mailbox, a real payment of ≥ $9/month
for 30+ days, a card different from the referrer's (once a real provider is live), and earns ≤ ~$1.50/month
of capacity, capped at 10. Buying the capacity is always cheaper.

**Platform invites as a spam channel.** Invite emails come from our domain to arbitrary addresses:
fixed template (the referrer's name, no free text), 20 per user per day, not to addresses that already
received a platform invite in the last 30 days, and the usual unsubscribe/complaint handling.

## API (sketch)

Customer side:

- `POST /invitations` `{email, scope: "organization"|"platform", role?, bonusOrgId?}` — platform scope:
  caller must admin `bonusOrgId` (default active org); rate-limited.
- `GET /invitations/:token`, `POST /invitations/accept` — unchanged shape; platform invites accept on sign-up.
- `GET /me/referral-link` → `{url, code, bonusOrgId}` (minted on first call) · `POST /me/referral-link/rotate`
  (old code stops working) · `PUT /me/referral-link {bonusOrgId}`.
- `GET /referrals?orgId=` → the caller's referrals (and, for admins, all referrals of the bonus org):
  status, plain reason, bonus, dates. Invitee shown as typed (invites) or masked `j***@gmail.com` (links).
- `DELETE /referrals/:id` — withdraw an unaccepted invite.
- `GET /organizations/:id/referral-bonus` → terms for this org's plan (deltas, milestones, cap, hold),
  slots used, and the active grants.
- `GET /me/entitlements`, `GET /organizations/:id/entitlements` → add `bonus` / `bonusFlags`.
- `POST /auth/signup` and the OAuth start take an optional `ref` / `invite` token.

Superadmin:

- `GET /referral-bonus` · `PUT /referral-bonus/:id` (sparse; `null` = inherit) — validated against
  `max_value_percent`; the response carries the computed value per referral.
- `GET /admin/referrals?status=&reason=` · `POST /admin/referrals/:id/approve` · `POST /admin/referrals/:id/revoke`.
- `GET /organizations/:id/grants` · `POST /organizations/:id/grants` · `DELETE /organizations/:id/grants/:gid`
  — manual additive grants.

## UI

- **Invite friends** (`/invite`; avatar menu, plus a hint on "limit reached" errors and the plans page:
  "Need more links? Get +100 for each friend who subscribes"):
  - the terms for the selected bonus organization ("Each friend who subscribes: +100 links, +5 pages. Up
    to 10 friends. Starts 30 days after their first payment, lasts while they pay");
  - referral link with copy and QR; email invite form; bonus-organization selector (orgs the user admins);
  - progress: "3 of 10 slots used · +300 links, +15 pages";
  - table: friend, sent, status chip (table above), bonus, "active from" date.
- **Organization limits** (Settings → Plan, usage meters, entitlement grids): "Short links: 1,000
  **+ 300 from referrals**" with a tooltip listing referrals and superadmin grants; usage meters use the
  effective value.
- **Plans page / composer**: "Your referral bonus (+300 links) stays on any plan"; prices and
  comparisons ignore bonuses.
- **Superadmin → Plans & Entitlements → Referral bonus** tab: one row per plan (`default` first), the
  same tri-state Inherit / value controls as the entitlement grid, a computed **value per referral**
  column, green/red against `min_payment × max_value_percent`, the ceiling, and the global settings.
- **Superadmin → Referrals**: review queue (flags: same IP, velocity, chargeback), search by referrer /
  invitee / org, approve / revoke; totals: referrals, paying, monthly revenue from referred accounts,
  bonus value granted.
- **Superadmin → Organization detail**: grants (referral and manual), add/end a manual grant.

## Notifications and audit

Referrer notifications (email via the mailer, later the in-app inbox): friend signed up, bonus on hold
("active on 2027-02-01"), bonus active, waiting for a slot, paused, removed. Never the invitee's payment details.

Organization notification events (`docs/NOTIFICATIONS.md`, optional, for admins who want them in Slack):
`referral.bonus_activated`, `referral.bonus_suspended` — `{referral: {id, status}, grants: [...]}`.

Audit (`docs/AUDIT.md`, `audit.Record` inside the same transaction as the change):

| Action | Actor | Org |
|--------|-------|-----|
| `referral.invited`, `referral.withdrawn`, `referral.link_rotated` | user | bonus org |
| `referral.signed_up`, `referral.qualified`, `referral.not_eligible` | system `referral` | bonus org |
| `referral.activated`, `referral.waiting`, `referral.suspended`, `referral.resumed`, `referral.ended` | system `referral` | bonus org |
| `referral.revoked`, `referral.approved` | system or superadmin | bonus org |
| `grant.created`, `grant.ended` (manual) | superadmin | the org |
| `referral_bonus.updated`, `settings.updated` (`referral.*`) | superadmin | platform |

## Edge cases

| Case | Behaviour |
|------|-----------|
| **Bonus organization deleted** | grants cascade away; referrals → `ended` (`reason = org_deleted`), `bonus_org_id` NULL. Not moved to another org. |
| **Referrer leaves the org, loses admin, or deletes the account** | the bonus stays with the organization: it was earned for it. Pending invites keep working. |
| **Invitee joins someone else's organization** as a member | no payment by the invitee → nothing. If they later admin and pay for an org without the referrer in it, it qualifies. |
| **Invitee owns several organizations** | one referral = one bonus. It stays active while **any** qualifying org of the invitee has a live paid subscription; `paying_org_id` follows the one currently paying. |
| **Referrer org changes plan** | grants keep their snapshot deltas and add to the new base; unlimited stays unlimited. New referrals use the new plan's row and cap. On Enterprise, new referrals are recorded but earn nothing (`enabled = false`); existing grants stay (no effect while unlimited). |
| **Invitee downgrades** to a cheaper paid plan | stays active (any live paid subscription counts after qualifying). To Free → suspended. |
| **Cap reached** | `waiting`, activated first-in-first-out when a slot frees. |
| **Cap lowered / config changed** (grandfathering) | existing grants keep their deltas and slots; the new values apply to referrals activated from now on. A superadmin bulk action "apply current values to active grants" may be added later. |
| **Refund** of the qualifying payment | during hold → `not_eligible: refunded`; after activation → `revoked`. Proration refunds of later changes don't matter. |
| **Annual invitee** | qualifies like monthly (`min_payment` compares the monthly equivalent); hold is still 30 days. |
| **Both an invite and a referral link** | the invite wins; one referral per invitee. |
| **Invitee was referred, then deletes the account and signs up again** | the new account matches the old one by `email_norm` → `existing_account`. |
| **Usage above the limit after a bonus ends** | nothing deleted; new items refused until usage drops. |
| **Independent (org-less) payers** | not billed today (`BILLING.md`); when they are, the same rules apply with the customer as the billing account. |

## Phases

1. **Email normalization**: `email_norm` column, Go + SQL function, backfill, set on every write. Useful
   on its own (duplicate-account visibility in superadmin screens).
2. **Grant layer**: `entitlement_grant`, the resolution change, `bonus` in the API, "+ N from referrals"
   display, superadmin manual grants.
3. **Platform invites and referral links**: invitation `scope`, new sealed-context kinds, `referral`
   records up to `signed_up`, the Invite friends page, sign-up checks.
4. **Referral bonus**: `referral_bonus` config + editor with value check, `OnPayment` hook in billing,
   hold, the hourly loop, suspension/resume, notifications, audit. Behind `referral.enabled`.
5. **Hardening**: review queue, velocity limit, disposable list refresh; card fingerprint and
   chargebacks once a real payment provider exists. Production launch only after the real provider.

## Open questions

1. **Free accounts per normalized email.** The `+tag` trick also lets anyone open many Free accounts
   today (each with its own Free org). Options: new accounts whose `email_norm` matches a live account get
   `max_owned_organizations = 0` until they pay; or one Free org per `email_norm`; or only flag it.
2. **Two-sided reward**: should the invitee also get something (e.g. a promo code, 20 % off the first
   3 months — `BILLING.md` already lists "referral codes (both sides get a discount)" for later)?
3. **Scale with the invitee's plan**: should a Pro invitee earn more than a Starter one (a multiplier per
   invitee plan)?
4. **Keep requiring `min_payment`** at every renewal, or is any live paid subscription enough after
   qualifying (current proposal)?
5. **Who may refer**: only admins of some organization (proposal), or also plain members / users with no
   organization (bonus on their personal account)?
6. **Bonus organization choice**: chosen per invite (proposal) or always the referrer's active org?
7. **Resume window** (90 days) and whether a suspended referral keeps its slot (proposal: it doesn't).
8. **Affiliates** beyond the cap: cash or revenue share for creators/agencies — separate program?
9. **Reason detail** for `existing_account`: generic (proposal) vs explicit.
10. **The numbers** above — to be reviewed together with final plan pricing (feature prices are still
    placeholders).

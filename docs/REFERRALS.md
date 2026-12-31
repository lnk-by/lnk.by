# Referrals ("friend brings friend")

Status: **implemented** (branch `feature/referrals`, migration `0051_referrals.sql`; the richer default formula
and usage meters on `feature/usage-promo`, migration `0057_referral_default_more.sql`, see `USAGE.md`; per-friends
steps, the step bonus and "every limit earnable" on `feature/usage-promo-2`, migration
`0059_referral_formula_round2.sql`; periodic contests in `REFERRAL_CONTESTS.md`, migration `0060`, off by default) behind the
`referral.enabled` setting, default **on** (a superadmin can switch it off in System settings or the
bonus editor). *Implementation notes* at the end list what was built and where
it differs from the first design; *Open questions* what remains.

A user invites someone to lnk.by. When the invited person starts **paying**, the inviter's organization
gets a **Referral bonus**: extra capacity (e.g. +100 short links) on top of whatever its plan gives,
**computed from what the invitee pays** (10 links per $1/month by default) and recomputed at every renewal
and plan change of the invitee. The bonus lasts while the invited account keeps paying, up to a cap.

Read first: `ENTITLEMENTS.md` (what a plan grants), `BILLING.md` (what it costs), `INVITATIONS.md`
(sealed-context invitations). This document adds one new layer to entitlements (**additive grants**), one
new kind of invitation (**platform invite**), and the rules that decide when a referral earns a bonus.

## Goals

1. **One invitation mechanism**, organization optional: "invite to my organization" (exists today) or
   "invite to lnk.by" (new). Plus a **personal referral link** per user.
2. The bonus is granted **when the invited account starts paying**, after a **hold**, as **extra
   capacity** added to the resolved entitlements, **proportional to what the invitee pays** and following
   it (up or down) at each renewal / plan change. It survives the inviter's plan changes.
3. **Configurable**: superadmins edit one global formula (rates per currency, caps, milestones) with a live
   value check; nothing hardcoded.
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
| UI | **Referral bonus** (the page and the menu item) |
| The formula / API | `referral_config` · `/referral-bonus` (terms), `/admin/referral-bonus` (editor) |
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
- Seats stay composer steps; no per-seat pricing. Since 0059 a seat **is** earnable, but only as a
  per-friends step (+1 member for every 10 paying friends), never by payment rate (see *Rewardable capabilities*).
- A referral link **is** offered, in addition to email invites. Reason: people share links in chats,
  posts and newsletters, where an email-bound invite is useless; email-only would also push users to send
  lots of invite emails from our domain (spam risk). The link is safe because every check happens at
  payment time, not at click time. The link is itself a lnk.by short link, so the user sees its clicks.
- **One referral per invitee, ever** (first invite accepted / first link used wins).

## User flows

### 1. Referrer invites

```
Referral bonus page
 ├─ copy my referral link  lnk.by/<key> → …/join?ref=K7P2QXAB   (multi-use, one per user, rotatable)
 └─ send by email: {email, bonus org}  → POST /referrals {email, bonusOrgId}
        └─ sealed_context(kind=platform_invite, email, payload={referrer, bonusOrg}, ttl 30d, max_uses 1)
           + referral(status=invited)
           + email "Alice invites you to lnk.by"   (fixed template, no free text; 20 per user per day)
```

Only admins of the bonus organization may name it, because the bonus changes that organization's limits.
A user who admins no organization may still share a link, but nothing is earned (open question).

### 2. Invitee signs up

- Opens the invite (`/join?invite=…`) or the referral link (`/join?ref=…`, usually through the referrer's
  lnk.by short link). The web app keeps the token/code in `localStorage` (a code for 30 days, so "look
  around first, sign up tomorrow" still counts; an invite beats a code).
- Signs up any way (email+password, social login, code login, Cognito). Once signed in, the web app calls
  `POST /referrals/claim {invite | ref}` and forgets the token/code. This works with every auth mode without
  threading tokens through each sign-up flow. Only **new** accounts count (created in the last 72 hours):
  an existing user who accepts a platform invite makes it *not eligible* (`existing_account`); an existing
  user following a referral link creates nothing.
- `referral.status = signed_up` and the sign-up checks (see *Abuse*) run. A failed check never blocks the
  sign-up; the referral is just marked *not eligible* with a reason. (A session implies a verified email
  where verification is required.)

### 3. Invitee pays → hold → active

```
billing: a succeeded payment (first payment, upgrade, renewal)        (same transaction)
   └─ referral.OnPaidTx(tx, {org, payment, amount, currency, period})
        live referrals paid by this org  → recompute the grants from the new price ("follow the payment")
        suspended, invitee admins org    → resume (active, or waiting if the cap is full)
        signed_up, invitee admins org    → qualifies? on_hold, hold_until = now + holdDays, paying_org_id
                                           below min_payment / currency without rates → stays signed_up (reason)

referral job (after each billing renewal run, hourly)
   on_hold and hold_until passed (and not waiting for review):
     paying org's subscription still live and the payment still succeeded?
       slot free under cap  → grants from the CURRENT price, status=active, milestones, notify referrer
       cap reached          → status=waiting
     otherwise              → not_eligible(stopped_paying | refunded)

billing: a refund of the paying org's latest subscription payment succeeded      (same transaction)
   └─ referral.OnRefundedTx(tx, org, payment)  → see "Refunds" below
```

### 4. Invitee stops paying → suspended

- Cancel at end of period: nothing changes until the subscription really ends (they paid for the period).
- Past due: the bonus stays during billing's retries (up to 7 days), which is the grace period.
- Subscription ends (`canceled`, moved to Free): grants → `suspended`, `referral.status = suspended`, the
  slot is freed (the oldest *waiting* referral of that organization is activated).
- Pays again within **90 days** (any organization the invitee admins, other than the bonus org): active
  again, no new hold, if a slot is free (else *waiting*), with the bonus computed from the new price. After
  90 days suspended → `ended`.
- A *waiting* referral whose invitee stops paying is paused as well (it had no grants).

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
    source_kind VARCHAR(20) NOT NULL CHECK (source_kind IN ('referral', 'referral_milestone',
                    'referral_step', 'referral_boost', 'superadmin')),             -- step / boost since 0059
    source_id   UUID,                      -- referral.id; NULL for superadmin / milestone / step / boost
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

Each referral grant stores its own `delta`, a snapshot of the formula applied to the invitee's price for the
current period; it is recomputed at the invitee's next renewal or plan change, so config edits apply from
the next recompute (see *Grandfathering* in *Edge cases*) or a superadmin's *Re-sync all organizations*. A side benefit: superadmins get **additive comps**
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
  per-feature hard limit (`referral_config.ceiling`, below) that protects against bugs and manual
  mistakes; it should never bite in normal use.
- **Shape**: `Entitlements` keeps its fields (now including bonuses, so enforcement call sites don't
  change) and gains `bonus map[string]int` and `bonusFlags []string` for display. Base = effective − bonus.
- **Cost**: one extra indexed query per resolution (small; can be folded into the resolve SQL as a CTE).
- **Over-limit after a bonus ends**: nothing is deleted; creating new items is refused until usage drops
  — the same as a downgrade today.

## Referral bonus configuration

**One global formula, no per-plan tiers.** The bonus is a function of **what the invitee pays**: per
rewardable feature a **rate** — units granted per 100 major currency units of the invitee's
**monthly-equivalent payment** (annual ÷ 12, floor) — so a $10 referrer who brings a $100 invitee gets
10× what a $10 invitee brings. Rates are set **per currency** by hand (prices are never converted), like
`referral.min_payment`; a currency without rates earns nothing (the editor says so). Each feature is
rounded down on its own.

```
counted      = min(monthly-equivalent payment, maxCounted[currency])          -- the per-referral cap
delta[f]     = floor(rate[currency][f] × counted / (100 × 10^minorDigits))    -- per rewardable feature
```

Rates are integers "per 100 major units" (10 links per $1 is stored as `1000`) so the arithmetic is exact
in minor units; the editor shows them per 1 unit too.

The formula is one JSON document (table `referral_config`, row `default`):

```sql
CREATE TABLE referral_config (
    id         VARCHAR(16) PRIMARY KEY,   -- 'default'
    config     JSONB NOT NULL,            -- below
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

```json
{
  "maxReferrals": 10,                     // cap: referrals with an active bonus at once, per bonus org
  "holdDays": 30,
  "rates": {"USD": {"max_short_urls": 1000, "max_landing_pages": 30, "max_campaigns": 10,
                    "max_routers": 5, "max_notification_subscriptions": 2, "storage_mb": 500}},
  "maxCounted": {"USD": 10000},           // per-referral cap: at most $100/month of payment counts
  "milestones": {"custom_keys": 3, "link_passwords": 10, "custom_qr": 10, "qr_stats": 10},  // flag while ≥ N active referrals; 0 = off
  "perReferrals": {"max_api_tokens": 10, "max_brand_protections": 10, "max_seats": 10,
                   "assistant_questions_monthly": 10},  // +units for every N active referrals; 0 = off
  "perReferralUnits": {"assistant_questions_monthly": 50}, // units per step (missing = 1; since 0064)
  "stepBonus": {"every": 10, "percent": 25, "maxSteps": 0},   // +25 % on the rate-based bonus per 10 active referrals
  "ceiling": {"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 150,
              "max_routers": 75, "max_notification_subscriptions": 30, "storage_mb": 7500,
              "max_api_tokens": 5, "max_brand_protections": 5, "max_seats": 5,
              "assistant_questions_monthly": 50}  // read-time safety net
}
```

This is the default since migration `0059`. History: 0051
seeded links, pages, campaigns and custom keys; 0057 added routers, subscriptions, storage and QR statistics
where the formula was still 0051's and never saved; 0059 replaces the formula wherever no superadmin ever
saved it (`updated_by IS NULL`). Both migrations are idempotent and leave a saved formula alone.

The per-referral cap is expressed as a cap on the **counted payment** rather than on the value: the value
is linear in the payment, so `maxCounted` bounds it exactly and the editor shows the resulting "at most
$X of capacity per referral".

Platform settings (System settings, `shared/service/settings`; the three marked * are also editable in the
bonus editor):

| Key | Default | Meaning |
|-----|---------|---------|
| `referral.enabled`* | `on` | global switch. Off = no new invitations, claims or qualifications; existing bonuses keep counting and still pause / end. On by default: production takes payments through a real provider, where a fake account costs more than it earns (principle 4); the fake provider is development-only (it refuses to start with `BILLING_LIVE=true`), so bonuses "earned" with it don't matter |
| `referral.min_payment`* | `USD:900` | minimum qualifying payment, monthly equivalent, per currency (minor units); a currency not listed never qualifies |
| `referral.max_value_percent`* | `37` (25 until 0059, 35 until 0069; a value a superadmin saved stays) | the editor refuses a formula whose bonus is worth more than this share of the payment, in any currency |
| `referral.resume_window` | `2160h` (90 d) | suspended → ended |
| `referral.invite_ttl` | `720h` (30 d) | platform invite lifetime |
| `referral.invites_per_day` | `20` | email invites per user per day |
| `referral.max_per_month` | `5` | qualifying referrals per bonus org per calendar month before the rest wait for a superadmin's review |
| `referral.extra_disposable_domains` / `referral.extra_free_mail_domains` | empty | additions to the built-in lists |

### Default numbers and their value

Seed plans: Free $0 (25 links / 3 pages / 1 campaign), Starter $9 (500 / 25 / 10), Pro $29 (10,000 / 250 /
100), Enterprise $99 (unlimited). Seed `feature_price` steps (USD/month): links 25 free · 500 $3 · 10,000
$12; pages 3 free · 25 $2 · 250 $6; campaigns 1 free · 10 $1 · 100 $3; routers 1 free · 10 $2 · 100 $5;
notification subscriptions 1 free · 5 $2 · 25 $5; storage 100 MB free · 1 GB $2 · 10 GB $6; API tokens 0 ·
2 $3 · 10 $8; brand protections 0 · 3 $3 · 25 $10; seats 2 free · 5 $3 · 25 $12; custom keys, branded QR,
password links, QR statistics $2 each.

| Part | Default | Unit price* | Share of the payment |
|------|---------|-------------|----------------------|
| `max_short_urls` rate | 10 per $1 (`1000`) | $0.0063 (25→500: $3 / 475) | 6.32 % |
| `max_landing_pages` rate | 0.3 per $1 (`30`; was 0.5 — lowered to make room) | $0.091 (3→25: $2 / 22) | 2.73 % |
| `max_campaigns` rate | 0.1 per $1 (`10`) | $0.111 (1→10: $1 / 9) | 1.11 % |
| `max_routers` rate | 1 per $20 (`5`) | $0.222 (1→10: $2 / 9) | 1.11 % |
| `max_notification_subscriptions` rate | 1 per $50 (`2`) | $0.50 (1→5: $2 / 4) | 1.00 % |
| `storage_mb` rate | 5 MB per $1 (`500`) | $0.0022 (100→1024: $2 / 924) | 1.08 % |
| **rates** | | | **13.35 %** |
| step bonus at its worst | +25 % at 10 active (= the cap: 1 step) | 13.35 % × 25 % | 3.34 % |
| milestone: custom keys at 3 | | $2 / 3 referrals / $9 minimum | 7.41 % |
| milestones: password links, branded QR, QR statistics at 10 | | $2 / 10 / $9 each | 6.67 % |
| per friends: +1 API token per 10 | | $1.50 (0→2: $3 / 2) / 10 / $9 | 1.67 % |
| per friends: +1 brand protection per 10, +1 seat per 10 | | $1 / 10 / $9 each | 2.22 % |
| per friends: +50 assistant questions a month per 10 (0064) | | 0.5¢ (0→200: $1 / 200) × 50 / 10 / $9 | 0.28 % |
| per friends: +1 monitored host per friend, ceiling 10 (0069) | | 10¢ (0→10: $1 / 10) / 1 / $9 | 1.11 % |
| **total (checked against 37 %)** | | | **36.04 %** ✓ (`TestEvaluateDefaultConfig`) |

USD is the only currency with rates by default; any other currency earns nothing (the editor notes it), so
the value check passes there trivially (0 %).

\* **How the value is computed** (live in the editor, `POST /admin/referral-bonus/check`): a feature's unit
price is the **dearest** per-unit price among its consecutive finite `feature_price` steps in that currency —
plan-independent and conservative (the real marginal price on a big plan is lower). The share of the
payment is `rate × unitPrice / 10^minorDigits` (independent of the payment, since the bonus is linear in
it). A milestone's price is spread over the referrals that unlock it, relative to the minimum payment; a
per-friends step the same way (one unit's price / N / minimum payment). The step bonus is counted at its
worst: the most steps a full organization reaches (`floor(maxReferrals / every)`, capped by `maxSteps`)
× `percent` × the rate share. A rate or step whose feature has no prices in that currency can't be valued
and is refused.

**What the product owner asked for, and what fits.** The ask was password links and branded QR at **1**
paying friend, +1 API token per **3**, +1 brand protection / seat per **5**, the step bonus, and a bit more
per $1 — all under 35 %. With today's placeholder prices that set is worth ~83 % of a $9 payment (one $2
feature for one $9 friend alone is 22 %), so the default keeps every one of those rewards **on** (every
limited screen can offer 🎁) at thresholds that fit: everything not counted per $1 unlocks at 10 friends
("10 paying friends: QR statistics, branded QR, password links, +1 API token, +1 seat, +1 brand protection
and +25 % on everything"), custom keys stay at 3, pages drop to 0.3 per $1. To get the low thresholds,
either raise `referral.max_value_percent` (password links at 1 instead of 10 alone needs ~55 %) or lower the seed feature
prices; the editor shows the effect live.

Examples (USD, defaults, one referral; the step bonus comes on top at 10 active):

| Invitee pays (monthly equivalent) | Bonus per referral | Value |
|-----------------------------------|--------------------|-------|
| $9 (Starter, the minimum) | +90 links, +2 pages, +45 MB | — |
| $10 | +100 links, +3 pages, +1 campaign, +50 MB | — |
| $20 | +200 links, +6 pages, +2 campaigns, +1 router, +100 MB | — |
| $29 (Pro) | +290 links, +8 pages, +2 campaigns, +1 router, +145 MB | — |
| $100 or more (capped) | +1,000 links, +30 pages, +10 campaigns, +5 routers, +2 subscriptions, +500 MB | $13.35 ($16.68 with the step bonus) |

Why these numbers:

- **A referral is worth at most ~35 % of what the invitee pays**, so a fake account always costs more than
  it earns, even with the step bonus; at the cap a fraudster pays 10 × ≥ $9/month for capacity priced (at
  the dearest step) below what they pay.
- **Every limited capability earns** (the product owner: "the more users, the better"; stimulate inviting
  even before the limit is reached): every meter and lock can honestly say how a friend raises it.
- **Fair**: a referrer who brings a big customer earns more than one who brings a small one, whatever plan
  the referrer is on.
- **Cap 10** active referrals and the $100 counted cap bound our exposure. Ceilings are above the reachable
  maximum (10 × the per-referral maximum × 1.25 for the step bonus, ×1.2–1.5 headroom) and only protect
  against bugs or manual mistakes.
- Values are configuration: change them in the editor, no deploy.

### Per-friends steps

`perReferrals[f] = N` grants **+U units of `f` for every N active referrals** of the bonus organization
(`floor(active / N) × U`; `U = perReferralUnits[f]`, 1 when missing — since 0064), for numeric capabilities
too dear per unit to grant per $1 (API tokens, brand protections, seats) or counted in large numbers
(assistant questions: +50 a month per 10 friends). The value check multiplies the step's value by `U`. One grant row per organization and feature (`source_kind = 'referral_step'`),
re-synced together with milestones whenever the count of active referrals changes (activation, suspension,
revocation, refund, a waiting referral filling a slot). Clamped, with the rate grants, by the ceiling.
Terms text: "+1 API token for every 3 paying friends."

### The step bonus ("on the house")

`stepBonus = {every: 10, percent: 25, maxSteps: 0}`: for every `every` active referrals the organization's
**rate-based** bonus grows by `percent` (`steps = floor(active / every)`, at most `maxSteps` when > 0; the
cap of active referrals and the ceiling bound it otherwise).

- **What it boosts**: the sum of the organization's active per-$ grants (`source_kind = 'referral'`), per
  feature: `boost[f] = floor(Σ referral deltas[f] × steps × percent / 100)`. **Not** milestones (on/off —
  nothing to multiply) and **not** per-friends steps (already "per N friends"; boosting them would double
  count the same friends). Stored as one row per organization and feature (`source_kind =
  'referral_boost'`).
- **When**: re-synced on every path that changes the active count *or* a referral's deltas — activation,
  recompute at renewal / plan change / refund, suspension, revocation (`syncOrgBonus`, the same place
  milestones are synced). Audited `referral.step_bonus_changed` (steps: `referral.step_changed`).
- **Value check**: the worst case — a full organization at the most steps (see above); default 3.34 %.
- **Customers see** it in the terms ("Every 10 paying friends: +25 % on your whole bonus, on the house"),
  the standing ("step bonus +25 % included") and what's next ("3 more paying friends to +25 % on your whole
  bonus", shown only while the next step is reachable under the cap).
- With the default cap of 10 the step is reachable once; raising the cap (exposure!) or lowering `every`
  makes more steps reachable — the value check follows.

### Re-sync all organizations

A saved formula otherwise reaches an organization only at its next referral event (a renewal, plan change,
refund, activation, suspension). `POST /admin/referrals/resync` (superadmin; `referral.Resync`) applies it to
everyone at once:

- **Which organizations**: those holding referral grants (`referral`, `referral_milestone`, `referral_step`,
  `referral_boost`; active or suspended) or earning through a live referral (on hold, active, waiting).
- **What**: for each active referral, the renewal recompute — its rate-based bonus from the paying
  organization's live subscription price less refunds ("follow the payment"; the last counted amount if that
  subscription is already gone), audited `referral.recomputed` when it changes; then milestones, per-friends
  steps and the step bonus (`syncOrgBonus`); then waiting referrals take slots a raised cap freed.
- **Each organization in its own transaction**: a failure is logged and counted in `failed`, the rest go on.
  `changed` counts organizations whose referral grants differ afterwards.
- **Idempotent**: a second run changes nothing. Audited `referral.resync` (superadmin, platform) with the
  counts; the per-organization changes keep their usual system `referral` entries.
- A lowered cap still takes no active slot away (see *Edge cases*).

Periodic **contests** (top referrers of the month/year get a temporary multiplier, overall and per country)
are in `REFERRAL_CONTESTS.md` (migration 0060, switched off by default; a superadmin switches them on after confirming the rules were reviewed for the countries where we operate).

### Rewardable capabilities

| Capability | Default | Why |
|-----------|---------|-----|
| `max_short_urls`, `max_landing_pages`, `max_campaigns` | **yes** | org-wide counters; easy to understand, easy to undo (stop creating) |
| `max_routers`, `max_notification_subscriptions`, `storage_mb` | **yes** (since 0057) | same kind; routers from $20, subscriptions from $50, 5 MB per $1 |
| `assistant_questions_monthly` | **per-friends step** (+50 per 10 active, since 0064) | "Ask lnk.by" for Free/Starter organizations that bring friends (docs/HELP_ASSISTANT.md); a question costs us ~0.1–0.5¢, valued at the dearest composable step (0.5¢), so 50 questions per 10 friends is 0.28 % of a $9 payment |
| `max_monitored_hosts` | **per-friends step** (+1 per active friend, ceiling 10, since 0069) | the "invite a paying friend → one more monitored host" prize (docs/LINK_HEALTH.md); the inviter gets a `health.bonus_slot` inbox item to choose the host |
| `max_api_tokens`, `max_brand_protections`, `max_seats` | **per-friends step** (+1 per 10 active, since 0059) | dear per unit ($1.50 / $1 / $1 at the first step), so never by rate; "+1 per N friends" is cheap (1.1–1.7 % at N = 10) and lets the API tokens, Brand protection and Members screens offer the invite. Seats were "no" before: they're what teams pay for. The product owner now wants every limit earnable, and one seat per 10 paying friends is far too slow to replace buying seats |
| `custom_keys`, `qr_stats` | milestone (3 and 10 active referrals) | features, not amounts; on/off by active-referral count |
| `link_passwords`, `custom_qr` | milestone at 10 (since 0059) | asked for at 1, but $2 for one $9 friend = 22 % alone; at 10 each costs 2.22 % |
| `smart_routing`, `custom_qr_refs` | milestone, configurable, 0 | $3 / $1; no room left under 35 % with the rest on |
| `max_owned_organizations` | **no** | per-user; more Free organizations is exactly the abuse we fight |
| `max_qr_codes_per_link`, `max_urls_per_campaign` | no | per-item limits; "+1 per link" is confusing, and the grant layer adds to org-wide values only |
| `stats_history_days`, `audit_days`, `max_visitor_period_days` | no | retention: revoking them would mean purging data |
| `stats_level`, `api_token_ttls`, … | no | access levels, not capacity; the grant layer has no "raise to at least" for levels (open question 11) |

## Referral records and invitation changes

```sql
-- platform invite: a new sealed_context kind 'platform_invite' — email-bound, max_uses 1,
--   organization_id = the bonus org (so its deletion cleans it up), payload {referral_id, referrer_id, bonus_org_id}

-- referral link: its own small table (not an unlimited sealed_context): one code per user
CREATE TABLE referral_link (
    customer_id  UUID PRIMARY KEY REFERENCES customer ON DELETE CASCADE,
    code         VARCHAR(16) NOT NULL UNIQUE,        -- 8 chars, no 0/O/1/I; rotatable
    bonus_org_id UUID REFERENCES organization ON DELETE SET NULL,
    short_key    VARCHAR(64),                         -- the lnk.by short link to /join?ref=CODE, if one was made
    created_at, updated_at
);

CREATE TABLE referral (
    id                  UUID PRIMARY KEY,
    referrer_id         UUID REFERENCES customer ON DELETE SET NULL,      -- history survives
    bonus_org_id        UUID REFERENCES organization ON DELETE SET NULL,
    source              VARCHAR(8) NOT NULL CHECK (source IN ('invite', 'link')),
    token               VARCHAR(32),               -- the platform invite it came from
    invitee_email       VARCHAR(255),              -- as typed (invite) or as signed up (link)
    invitee_email_norm  VARCHAR(255),
    invitee_id          UUID UNIQUE REFERENCES customer ON DELETE SET NULL,  -- one referral per invitee, ever
    status              VARCHAR(12) NOT NULL,      -- see Referral statuses
    reason              VARCHAR(32),               -- see Abuse and the statuses
    paying_org_id       UUID,                      -- no FK: history
    first_payment_id    UUID,
    currency            VARCHAR(3),                -- of the paying subscription
    counted_minor       BIGINT,                    -- the monthly-equivalent payment the bonus was last computed from
    pending_notice      VARCHAR(24),               -- an email to the referrer not sent yet
    signed_up_at, qualified_at, hold_until, activated_at, suspended_at, ended_at, created_at, updated_at
);
```

- Platform invitations have their own endpoint (`POST /referrals`), not a `scope` on `POST /invitations`:
  the two share the sealed-context machinery but nothing else (no role, no membership, a different
  email, rate limit and lifetime), so one endpoint with a mode would only mix two validations.
- Several people may invite the same address; the first accepted wins, the others become `canceled`
  (`other_referral`). A second invitation to the same normalized address within 30 days is refused.
- An org invite never earns, even if the person later creates their own organization and pays.
- Precedence: an email invite beats a referral link in the same browser (explicit beats ambient).
- The referral link's short link is created in the bonus organization (it counts towards its link quota;
  when the quota is full the plain `/join?ref=` URL is used). Its clicks show in the org's analytics.

## Email normalization

Store the email **exactly as typed**; add a hidden normalized copy used only for comparisons.

```sql
ALTER TABLE customer ADD COLUMN email_norm VARCHAR(255);
CREATE INDEX idx_customer_email_norm ON customer (email_norm);   -- NOT unique: existing accounts may collide
```

Rules (`referral.NormalizeEmail` in `shared/service/referral/emailnorm.go`, mirrored by the `IMMUTABLE` SQL
function `email_normalize(text)`; a test asserts both give the same result on a fixture list):

1. trim, lowercase the whole address (punycode domains stay punycode);
2. `googlemail.com` → `gmail.com`;
3. drop everything from the first `+` in the local part, for **all** domains;
4. drop dots in the local part for `gmail.com` only.

`John.Smith+promo@GoogleMail.com` → `johnsmith@gmail.com`; `j.smith+x@acme.com` → `j.smith@acme.com`.

- Set on every write of `customer.email` by a `BEFORE INSERT OR UPDATE OF email` trigger
  (`trg_customer_email_norm`), so no write path can forget it; backfilled for all existing rows (all
  statuses: deleted and cancelled accounts count as "existing" too).
- The existing unique index on `lower(email)` stays as is. Normalization **never blocks** sign-up or
  login; "good guys" see their address untouched, abusers see that `+1` doesn't create a new person for
  referrals.

## Abuse

Checks run at **sign-up** (the claim) and at **qualifying payment**. None blocks the sign-up. A failed
check sets `not_eligible` + `reason`. Rows marked *(later)* are not built yet (see *Open questions*).

| Check | When | Result |
|-------|------|--------|
| invitee `email_norm` = referrer's `email_norm` | sign-up | not eligible: `self` |
| invitee `email_norm` matches any other account (any status) created earlier | sign-up | not eligible: `existing_account` |
| same company domain as the referrer (not a free-mail domain) | sign-up | not eligible: `colleague` — "invite them to your organization instead" |
| disposable-email domain (a short built-in list + `referral.extra_disposable_domains`; the full CC0 list is *(later)*) | sign-up | not eligible: `disposable` |
| the bonus organization is missing (the referrer admins none) | sign-up | not eligible: `no_bonus_org` |
| the paying org is not one the invitee admins, is the bonus org, has the referrer as a member, or already pays for another live referral | payment | doesn't qualify (stays `signed_up`) |
| paid in a currency without rates or without a minimum | payment | doesn't qualify (`signed_up`, reason `currency`) |
| below `referral.min_payment` | payment | doesn't qualify yet (`signed_up`, reason `below_minimum`; a later bigger payment may) |
| the paying subscription ended during the hold | hold end / event | not eligible: `stopped_paying` |
| the payment the referral follows is refunded (fully, or below `min_payment`) during the hold | refund | not eligible: `refunded` |
| the same after activation (or while waiting) | refund | revoked: `refunded` |
| a chargeback | event | revoked *(later: no provider reports chargebacks yet)* |
| invitee blocked or deleted | event | revoked: `invitee_blocked` |
| more than `referral.max_per_month` qualifying in a month for one bonus org | payment | `on_hold` with `reason = review`: a superadmin approves or rejects |
| same sign-up IP / device as the referrer | sign-up | flag only, shown in review *(later)* |
| same payment-card fingerprint as any payment of the bonus org (real provider only: e.g. Stripe `card.fingerprint`) | payment | not eligible: `same_payer` *(later)* |

**What the referrer is told.** Plain, short reasons for `self`, `colleague`, `disposable`, refunds and
"friend's plan ended". For `existing_account` only "Doesn't qualify — referrals count for people new to
lnk.by", so the page can't be used to test whether an address has an account. (The leak is small anyway:
the check runs after a *verified* sign-up, which needs the mailbox.)

**Why the rest is unprofitable.** A fake referral needs a verified mailbox, a real payment of ≥ $9/month
for 30+ days, a card different from the referrer's (once a real provider is live), and earns capacity worth
≤ ~12 % of what it pays (+ the milestone), capped at 10 referrals and $100/month counted each. Buying the
capacity is always cheaper.

**Platform invites as a spam channel.** Invite emails come from our domain to arbitrary addresses:
fixed template (the referrer's name, no free text), 20 per user per day, not to addresses that already
received a platform invite in the last 30 days (normalized), and the usual unsubscribe/complaint handling
*(later, with the mail provider)*.

## API

All in `shared/httpapi/referrals.go`, documented in `openapi.yaml` (tag `referrals`).

Customer side (the actions answer 403 while `referral.enabled` is off):

- `GET /referral-bonus?orgId=` → the terms (rates per currency by entitlement field, `maxCounted`,
  `minPayment`, milestones, cap, hold, resume days, `enabled`) and, for an org the caller belongs to
  (default the active one), slots used (`active`, `waiting`) and what referrals add now (`bonus`, `flags`).
  Works while the program is off (the web hides the page from `enabled`).
- `GET /me/referral-link` → `{code, bonusOrgId, shortKey, url, shortUrl}` (minted on first call, with a
  lnk.by short link in the bonus org when one can be made) · `PUT /me/referral-link {bonusOrgId}` ·
  `POST /me/referral-link/rotate` (old code stops working; a new short link).
- `POST /referrals {email, bonusOrgId?}` → 201 `{referral, sent}` — a platform invitation (caller admins
  the bonus org, default the active one); 409 invited recently, 429 daily limit.
- `GET /referrals?orgId=` → the caller's referrals and, for an org they admin, every referral earning for
  it: status, plain reason, bonus (by entitlement field), dates. Invitee as typed (invites) or masked
  `j***@gmail.com` (links). The `review` reason is not shown to customers.
- `DELETE /referrals/:id` — withdraw an unaccepted invitation.
- `POST /referrals/claim {invite?, ref?}` → `{referral | null}` — after sign-up (see *User flows*).
- `GET /referral-invites/:token` (public) → `{referrer, email, expired}` for the invitation page.
- `GET /me/entitlements`, `GET /organizations/:id/entitlements`, `…/members/:cid/entitlements` → effective
  values include grants, plus `bonus` / `bonusFlags`.

Superadmin:

- `GET /admin/referral-bonus` → the formula with its value check per currency · `POST
  /admin/referral-bonus/check {config, settings?}` (live check, saves nothing) · `PUT /admin/referral-bonus
  {config, settings?}` (`settings`: `enabled`, `minPayment`, `maxValuePercent`) — refused with 400 and the
  `evaluation` when a currency breaks `max_value_percent` or can't be valued.
- `GET /admin/referrals?status=&reason=&org=&q=&limit=&offset=` · `GET /admin/referrals/:id` ·
  `POST /admin/referrals/:id/approve` (review queue) · `POST /admin/referrals/:id/revoke` ·
  `POST /admin/referrals/:id/release-hold` (test payment provider only: end the hold now) ·
  `POST /admin/referrals/run` (run the job now) ·
  `POST /admin/referrals/resync` → `{organizations, changed, failed}`: apply the current formula to every
  organization now (see *Re-sync all organizations*).
- `GET /organizations/:id/grants` · `POST /organizations/:id/grants {feature, delta | flag, validUntil?,
  note?}` · `DELETE /organizations/:id/grants/:gid` — additive comps (referral grants end with their
  referral).

## UI

- **Referral bonus** (`/referrals`; avatar menu item while `enabled`): the terms rendered from the rates
  ("10 short links, 0.5 landing pages per $1 a month …", minimum, counted cap, hold, cap, milestones), the
  standing ("Slots used: 3 of 10 · +300 short links …", waiting count), the referral link (short link
  preferred) with Copy and Rotate, the bonus-organization selector (orgs the user admins), the email invite
  form, and the referrals table (friend, source, date, status chip with plain reason, bonus; Withdraw for
  unaccepted invitations).
- **`/join?invite=…|ref=…`** (public): remembers the token/code (`web/src/lib/referral.ts`; an invite beats a
  ref; 30 days), shows "<referrer> invites you to lnk.by" for invitations, links to sign up / sign in. The app
  shell claims once signed in (`POST /referrals/claim`) and forgets it (kept on 403 / network errors).
- **Limits**: effective values show "1,000 + 300 bonus" (the ⚡ Limits grids, Campaigns usage, Settings →
  Plan note, Plans page "your bonus stays on any plan"); plan cards and prices ignore bonuses. The label says
  "bonus", not "Referral bonus", because `bonus` also contains superadmin comps.
- **Superadmin → Referral bonus** (`/admin/referrals`): the formula editor (switch, cap, hold, max value %,
  rates per currency × feature entered per 1 unit, minimum and counted cap per currency, milestones,
  per-friends steps, the step bonus, ceiling) with the **live value check** (per currency: total % vs the
  limit in green/red, rate, milestone, per-friends and step-bonus shares, "at most $X per referral", examples, notes and problems); a **Referrals** tab (filters
  incl. the review queue, Approve, Revoke, "End hold now (test)", "Run referral job now", "Re-sync all
  organizations"). After a successful save the editor says "Saved. Organizations get the new formula at
  their next referral event." with a **Re-sync all now** button; both re-sync buttons ask for confirmation
  and then show the result ("Re-synced 12 organizations, 3 changed").
- **Superadmin → Organizations → 🎁 Grants**: an organization's grants (referral, milestone, comps), add a
  comp, end a comp.
- **Which invitation is which**: the Referral bonus page says the friend gets their own account and organization (not
  a seat in yours) and links to Organizations for teammates; the Organizations invite form says it adds a teammate
  and, while the program is on, links to Referral bonus; the superadmin page links to the personal page.
- **Usage meters and nudges** (`USAGE.md`): "2 of 5 campaigns" on every list that counts against the plan,
  with Upgrade, "🎁 Get more free — invite a friend" and an always-visible hint line ("🎁 +1 API token for
  every 10 paying friends"), only for what the formula rewards, the Plan
  screen's Usage card and promo card, the composer and after-payment lines, and the invite option on limit
  errors and locked features. The bonus icon 🎁 is one shared constant (`BONUS_ICON` / `<BonusIcon />`).
- **QR code of the referral link**: a "QR code" button next to Copy opens the usual QR panel for the link's
  short link (it lives in the bonus organization, so the panel's requests name that organization, not the
  active one). Scans count as that link's QR scans. A plain QR works on every plan; a logo and extra codes
  follow the bonus organization's plan. "New link" warns that printed QR codes stop working too.

## Notifications and audit

Referrer notifications (email via the mailer, later the in-app inbox): friend signed up, bonus on hold
("active on 2027-02-01"), bonus active, waiting for a slot, paused, removed. Never the invitee's payment details.

Built: status changes queue a notice on the referral (`pending_notice`) inside the same transaction; it is
emailed after the commit (`referral.FlushNotices`, also run by the job, so a failed send is retried):
signed up, on hold ("starts on …"), active (with the bonus), waiting, paused, ended / removed, doesn't
qualify.

Organization notification events (`docs/NOTIFICATIONS.md`, `referral.bonus_activated` /
`referral.bonus_suspended`) are *not built yet*.

Audit (`docs/AUDIT.md`, `audit.Record` inside the same transaction as the change):

| Action | Actor | Org |
|--------|-------|-----|
| `referral.invited`, `referral.withdrawn`, `referral.link_rotated` | user | bonus org |
| `referral.signed_up`, `referral.qualified`, `referral.not_eligible` | system `referral` | bonus org |
| `referral.activated`, `referral.recomputed` (before/after deltas), `referral.waiting`, `referral.suspended`, `referral.resumed`, `referral.ended`, `referral.milestone_granted`, `referral.milestone_ended`, `referral.step_changed`, `referral.step_bonus_changed` (before/after, active count) | system `referral` | bonus org |
| `referral.revoked`, `referral.approved` | system or superadmin | bonus org |
| `grant.created`, `grant.ended` (manual) | superadmin | the org |
| `referral_bonus.updated`, `settings.updated` (`referral.*`), `referral.resync` (counts) | superadmin | platform |

## Edge cases

| Case | Behaviour |
|------|-----------|
| **Bonus organization deleted** | grants cascade away; referrals → `ended` (`reason = org_deleted`), `bonus_org_id` NULL. Not moved to another org. |
| **Referrer leaves the org, loses admin, or deletes the account** | the bonus stays with the organization: it was earned for it. Pending invites keep working. |
| **Invitee joins someone else's organization** as a member | no payment by the invitee → nothing. If they later admin and pay for an org without the referrer in it, it qualifies. |
| **Invitee owns several organizations** | one referral = one bonus. It stays active while **any** qualifying org of the invitee has a live paid subscription; `paying_org_id` follows the one currently paying. |
| **Referrer org changes plan** | grants add to the new base; unlimited stays unlimited (nothing is shown as bonus there). The formula doesn't depend on the referrer's plan. |
| **Invitee upgrades / downgrades** a paid plan | the bonus is recomputed from the new price when it takes effect (an upgrade at once, a downgrade at renewal), up or down — still above `min_payment` or not (qualifying is checked once). To Free → suspended. |
| **Cap reached** | `waiting`, activated first-in-first-out when a slot frees. |
| **Cap lowered / config changed** (grandfathering) | grants are a snapshot per period: config edits apply to each referral at its **next recompute** (the invitee's next renewal or plan change) or activation; until then its grants keep their deltas — unless a superadmin runs **Re-sync all organizations**. A lowered cap keeps the referrals already active (no slot is taken away); new ones wait. |
| **Refund** of an invitee's payment | see *Refunds*: during the hold → `not_eligible: refunded`; after activation → `revoked: refunded`; partial → the bonus follows what is left. |
| **Annual invitee** | qualifies and earns on the monthly equivalent (annual ÷ 12, floor); hold is still 30 days. |
| **A discounted invitee** | the bonus follows what is actually charged (the quote's amount after discounts); a renewal fully covered by a promo recomputes to nothing. |
| **Both an invite and a referral link** | the invite wins; one referral per invitee. |
| **Invitee was referred, then deletes the account and signs up again** | the new account matches the old one by `email_norm` → `existing_account`. |
| **Usage above the limit after a bonus ends** | nothing deleted; new items refused until usage drops. |
| **Independent (org-less) payers** | not billed today (`BILLING.md`); when they are, the same rules apply with the customer as the billing account. |

## Refunds

A superadmin's refund (`BILLING.md`, "Refunds") reaches the bonus in the transaction that marks the refund
`succeeded` (`billing.Refund` → `referral.OnRefundedTx`). A failed refund does nothing.

- **Which payment counts.** The bonus follows the paying organization's **latest succeeded subscription
  payment** (first payment, renewal or upgrade). Only a refund of that payment changes anything: a refund
  of an earlier period's payment leaves the bonus alone, because a later payment funds it now. This also
  covers the hold (the qualifying payment is the latest one until the first renewal).
- **What is left** = that payment's price (its quote's amount, the price the bonus is computed from) less
  its succeeded refunds, as a monthly equivalent.
  - nothing left, or less than `referral.min_payment` → treated as a full refund: a referral **on hold**
    doesn't qualify (`not_eligible`, reason `refunded`, audited `referral.not_eligible`, the referrer gets
    the "doesn't qualify" notice); an **active** or **waiting** one is **revoked** (reason `refunded`,
    grants revoked, milestones re-synced, the freed slot goes to the oldest waiting referral, audited
    `referral.revoked`, the "removed" notice) — the same path as a superadmin's revoke. Revoked is final: a
    later payment does not bring it back (a refund is the strongest abuse signal we have).
  - otherwise → **recomputed** from what is left (`counted_minor`, the grants of an active referral,
    audited `referral.recomputed`). A held or waiting referral keeps its place, and when it activates its
    bonus is computed from the subscription price less the refunds of the latest payment.
  - the next renewal is a new payment, so the bonus follows the full price again.
- **Idempotent.** The hook reads the refund totals from the database, not the refund's amount, so running
  it twice changes nothing; a replayed refund request (same idempotency key) doesn't reach it at all.
- **Refund and cancel** applies the refund first (revoke or recompute), then ends the subscription, which
  pauses a bonus that survived the refund (`OnSubscriptionEndedTx`).
- **Upgrades (proration).** The bonus follows the new plan's price, not the prorated charge, so a refund
  of an upgrade charge lowers the counted price by the amount returned (an approximation: e.g. a $10
  upgrade charge to a $29 plan fully refunded → counted as $19). A refunded upgrade is not undone.
- **Known edge.** A renewal fully covered by a discount has no payment row, so the previous period's
  payment is still "the latest": refunding it then takes the (already zero) bonus away for good.

## Where it runs

| What | Standalone server | AWS |
|------|-------------------|-----|
| API routes, claim, invitations, editor | the server | the API lambda (same router) |
| billing hooks (qualify, recompute, pause) | in billing's transactions: checkout / fake pay / upgrade requests, and the renewal loop | the API lambda for request-driven payments; renewals only where the renewal loop runs |
| the referral job (`referral.RunDue`: holds, waiting slots, resume windows, expired invitations, notices) | after each run of billing's renewal loop (`BILLING_RENEWAL_INTERVAL`, default hourly) | **not scheduled yet** — like billing renewals (see `BILLING.md`, "Not built yet"); a scheduled lambda calling `billing.RenewDue` + `referral.RunDue` is the follow-up, and `POST /admin/referrals/run` works meanwhile |

No new loop: the job piggybacks on the renewal loop because both are hourly, billing-driven and need the
same deployment. It is cheap (indexed by status; one transaction per changed referral), so no batching or
caching is needed at today's scale.

## Trying it with the fake payment provider

1. The program is on by default (if a superadmin switched it off: System settings → `referral.enabled` =
   on, or the Referral bonus editor's switch).
2. As Alice (admin of org A): Referral bonus page → copy the referral link (or invite by email; with the log
   mailer the invitation link is in the server log).
3. In another browser, open the link, sign up as Bob (a different email domain, not a `+alias` of Alice),
   then on `/plan` buy Starter for Bob's own org and **Pay** on the test checkout page → Alice sees
   "Paying — bonus on <date>".
4. As the superadmin: Referral bonus → Referrals → **End hold now (test)** → Alice's limits show
   "25 + 90 from Referral bonus".
5. Bob upgrades to Pro → Alice's bonus becomes +290 links; "Renew now (test)" after a scheduled downgrade
   or a cancel shows the recompute down / the pause (`POST /billing/fake/renew/:orgId`).

## Implementation notes

Code: migration `0051_referrals.sql` (mirrored in `create.sql` / `drop.sql`); `shared/service/referral`
(config + value check, invitations, links, claim, lifecycle hooks, job, superadmin actions, grants, notices,
email normalization); `shared/service/entitlement/grants.go` (resolution); hooks in
`shared/service/billing` (`paid`, `applyUpgrade`, `renewed`, `end`, the renewal loop),
`shared/service/tenant/orgdelete.go` (org deleted) and `shared/service/customer` (`SetStatus`: invitee
blocked / deleted → revoked); routes `shared/httpapi/referrals.go`.

Where it differs from the first design, and why:

- **One formula, not per-plan rows** (the user's decision): `referral_config` replaces the `referral_bonus`
  inheritance tree; the bonus is proportional to the invitee's payment and recomputed at each renewal /
  plan change; milestones are global.
- **Per-referral cap** = `maxCounted` (the most monthly payment counted) rather than a value cap: same
  effect (value is linear in payment), simpler to explain ("up to $100/month counts").
- **Claim after sign-in** (`POST /referrals/claim`) instead of tokens in `POST /auth/signup` / OAuth
  `state`: works with every auth mode, and "new account" = created in the last 72 hours.
- **`referral_link` table** instead of unlimited sealed contexts (no `max_uses` change).
- **Platform invitations** have their own endpoint (`POST /referrals`), not `POST /invitations {scope}`.
- **Who qualifies**: the invitee must **admin** the paying organization (any payment of it — first,
  upgrade or renewal — can qualify a signed-up referral), instead of "the payment was made by the
  invitee": renewals have no payer, and an invitee who paid below the minimum first can qualify later.
- **One paying org pays for one referral** at a time (two invitees admin the same org → one bonus).
- **Grants** have one row per (referral, feature), updated in place on recompute, plus one milestone row per
  (org, feature); the read-time ceiling clamps referral grants only (superadmin comps are not clamped).
- **Members**: grants add only to values a member inherits; a member's explicit override wins (checked per
  column on the member's own bundle).
- **`referral.enabled` off** stops new invitations, claims, qualifications and activations; existing grants
  keep counting, and pausing / ending still happens (switching the program off doesn't take away earned
  capacity).

Decisions taken on the first design's open questions (unless the user's decisions above changed them):
1 Free accounts per normalized email — only flagged (the referral checks); limiting Free orgs is left open.
2 Two-sided reward — not built (open). 3 Scale with the invitee's plan — superseded: the bonus is
proportional to the payment. 4 `min_payment` only at qualification; afterwards any live paid subscription
counts (the bonus shrinks with the payment). 5 Only admins of some organization earn (others may share a
link; the referral records `no_bonus_org`). 6 Bonus org chosen per invite / per link (default the active
org). 7 Resume window 90 days; a paused referral does not keep its slot. 8 Affiliates — separate program,
not built. 9 `existing_account` reason shown generically.

## Open questions

1. **Chargebacks, and refunds made outside lnk.by** (in the provider's dashboard): the provider's
   `refund.succeeded` webhook is still a no-op in billing, so only refunds made on the Payments screen
   reach the bonus (see *Refunds*). Hook chargebacks / external refunds in with the real provider.
2. **Scheduled job on AWS**: run `billing.RenewDue` + `referral.RunDue` from a scheduled lambda.
3. **Organization notification events** `referral.bonus_activated` / `referral.bonus_suspended` (Slack,
   webhooks) — not built; referrers get emails only.
4. **Review signals**: same sign-up IP / device, card fingerprint (`same_payer`, real provider only),
   chargeback flag; totals on the superadmin screen (paying referred accounts, revenue, bonus value).
5. **Disposable-domain list**: ship the CC0 `disposable-email-domains` list (refreshed per release) instead
   of the short built-in one.
6. **Free accounts per normalized email** (first design, question 1): `max_owned_organizations = 0` for new
   accounts whose `email_norm` matches a live account, one Free org per `email_norm`, or only flag.
7. **Two-sided reward**: a promo code for the invitee (needs promo codes, `BILLING.md` phase 4).
8. **Affiliates** beyond the cap: cash / revenue share — a separate program.
9. **The numbers** (rates, `maxCounted`, cap 10, hold 30 days, custom keys at 3, everything else at 10)
   — to be reviewed with final pricing; feature prices are still placeholders, and the value check follows
   them. The product owner's low thresholds (password links / branded QR at 1, API token per 3, seat and
   brand protection per 5) need a higher `max_value_percent` or lower prices (see *Default numbers*).
12. **Formula edits and org-wide grants**: ~~re-synced only on each organization's next referral event~~ —
    resolved: **Re-sync all organizations** (`POST /admin/referrals/resync`), offered right after saving the
    formula. Open: run it automatically on save (today it's a deliberate second click, since limits may go
    down).
13. **Contests** — `REFERRAL_CONTESTS.md` (design only).
10. **Unsubscribe / complaint handling** for platform invitation emails, with the production mail provider.
11. **Levels as a bonus** (a stats level, a longer visitor period): would need a "raise to at least N" grant
    (today grants add numbers or turn flags on) and a price per level in the value check; worth it if the
    stats tease should also offer the invite.

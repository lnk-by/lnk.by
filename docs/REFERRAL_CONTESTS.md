# Referral contests (design only)

Status: **design, not built.** A continuation of the Referral bonus (`REFERRALS.md`): same referrals, same
grants, same editor — built as its own phase / branch.

Periodic competitions among referrers: the top referrer(s) of a **month** or a **year** — **overall** and
**per country** — get a **temporary multiplier** on their Referral bonus for the next period (e.g. 2× for
the monthly winner, 4× for the yearly; all configurable). Goal (product owner): "the more users, the
better" — give heavy referrers a reason to keep going after the cap of 10 active friends is near.

## Separate feature or continuation?

**Continuation.** Everything a contest needs already exists in the Referral bonus: the qualified referral
(after the 30-day hold, a real payment), the bonus organization, the additive grant layer (a temporary
grant is a grant with `valid_until`), the value check, the editor, notices and audit. A separate feature
would duplicate the "what counts" rules and drift from them. It is big enough for its own phase and
branch (`feature/referral-contests`), its own config block and its own screens, but it is not a separate
program: it switches off with `referral.enabled`, and its prize is just more Referral bonus.

## What counts

- **A qualified paying referral**: a referral that became `active` (the hold passed, the payment wasn't
  refunded, the referral wasn't revoked) **during the period**, credited to its bonus organization. Not
  sign-ups (free, trivially faked), not invitations sent, not referrals still on hold.
- Counted by the **activation date** — the day the 30-day hold completes — so it is final when counted:
  refunds during the hold already made it `not_eligible`. Stated plainly: the **"December winner"** is the
  organization with the most friends who became **confirmed paying users in December**; the result is
  announced on 1 January and is final. Rules-page wording: *"A friend counts in the month their first 30
  paid days complete."* A referral revoked later (chargeback, superadmin) is **removed from
  the period it was counted in** while the period is open, and, after the close, revokes the prize if it
  changes the ranking (see *Anti-abuse*).
- `waiting` referrals (the cap was full) **count**: they are qualified paying friends; the cap limits the
  bonus, not the contest. This is exactly what makes the contest interesting for referrers at the cap.
- Who competes: the **bonus organization** (the bonus belongs to it; the referral link's owner is shown as
  its display name). One entry per organization.

### Why not count by the payment month

Rejected alternative: count a friend in the month of their **first payment**. A December payment's hold
ends in January, so the December result would either be announced ~30 days late (early February) or be
**provisional** and change when refunds land during the hold — a winner announced and then taken back.
Counting by the day the hold completes keeps the announcement on the 1st and final; the cost is that a
friend who pays in late December counts for January, which the rules page says plainly.

### Why not a day (or a week)

The hold is 30 days: a friend who pays today counts in about a month. A daily contest would rank
activations whose sign-ups happened a month earlier, in batches decided by billing timing, with
single-digit counts where ties dominate — noise, and an invitation to time payments. A **month** has
enough activations to rank; a **year** rewards sustained effort. A **week** is possible later (same code,
`period = week`) once volumes are large (rule of thumb: the weekly winner usually has ≥ 5); not at launch.

## Ranking and ties

1. More qualified referrals in the period.
2. Tie → more **paid amount** counted (sum of `counted_minor` of those referrals, in the contest currency;
   per currency contests, see below) — rewards bigger customers, like the bonus itself.
3. Still tied → whoever reached the count **first** (the earlier last activation).
4. Still tied (same second) → all tied entries share the place (each gets the prize).

**Minimum to qualify**: `minQualified` (default 3 a month, 10 a year). Below it nobody wins: no prize is
better than a prize for 1 friend in a quiet country.

**Places**: `winners` per contest (default 1; configurable, e.g. top 3 with 2× / 1.5× / 1.25×).

**Currencies**: the multiplier is currency-free, but tie-break 2 sums amounts: compare in the platform's
first billing currency, using only referrals paid in it, and fall back to rule 3 when the tied entries
were paid in different currencies (no FX conversion, as everywhere in billing).

## The prize

- A **temporary multiplier** on the winner organization's **rate-based** Referral bonus for the next
  period (a month for a monthly win, a year for a yearly one): stored as grants `source_kind =
  'referral_contest'` (a new kind, like `referral_boost`), `valid_until` = the end of the prize period, one
  row per feature: `delta = floor(Σ active referral deltas[f] × (multiplier − 1))`, re-synced by the same
  `syncOrgBonus` (so it follows the bonus as friends come and go during the prize period). Milestones and
  per-friends steps are not multiplied (the step bonus's rule, same reason).
- Overall and country prizes **don't stack**: the higher multiplier applies. Monthly and yearly prizes
  **stack multiplicatively up to** `maxMultiplier` (default 8×).
- **Hard ceiling**: the existing per-feature ceiling still clamps the total referral bonus (rate + step
  bonus + contest). Raise ceilings deliberately if 8× should be reachable; otherwise the ceiling is the
  real prize limit, which is the safe default.
- **Value check impact**: a prize is not per referral but a rare, bounded cost, so it gets its own check
  next to `max_value_percent`. Rule: **the prize may be worth at most `max_value_percent` of what the
  winner's qualified referrals pay over the prize period.** Worth of a prize ≈ (multiplier − 1) × the
  winner's rate bonus at the start × the period, priced like the value check (dearest step). Since the
  rate bonus is itself ≤ ~13 % of those friends' payments, a 2× prize adds ≤ ~13 % more and passes; 8× would
  add ~93 % and fails unless ceilings clamp it — so in practice the per-feature ceilings (and
  `maxMultiplier`) are the real limit, and the editor shows the worst case per configured multiplier and
  refuses a config that breaks the rule. The worst case is computed for an organization at the cap with
  `minQualified` friends at the minimum payment.
- The prize is **capacity, not cash** (no payouts, no transferable value) — this matters legally, below.

## Which country

Options: (a) the bonus organization's **expected country** (`organization.expected_country`, the existing
per-org geo hint, `PROXY_GEO_CONFIG`), (b) the **billing country** (from the payment provider — not
available with the fake provider, and many referrers are on Free and have none), (c) the referrer's
**sign-up geo** (IP-derived, VPN-able).

**Recommended: (a) the organization's expected country, frozen at the period start** (snapshotted into the
entry when the period opens or when the org first gets a qualified referral in the period). An org
without one competes only overall. Changing it mid-period affects the *next* period only. Anti-gaming: a
superadmin can see, per winner, the countries of the winner's referred customers (their orgs' expected /
billing countries); a "country" winner whose friends are all elsewhere is flagged for review, not
auto-paid. Later, when a real provider gives billing countries, prefer the billing country of paying
referrers (b) where present.

## Privacy

- No public leaderboard of emails or organization names by default. Each referrer sees **their own** rank:
  "You're #3 this month (5 paying friends) · #1 in Israel" and the gap: "2 more to reach #2".
- Optional **public display name** (opt-in per organization, e.g. "Acme" or a nickname) to appear in a
  top-10 list; never emails; counts only, no amounts.
- Winners are announced to themselves (notice) and, if opted in, on the leaderboard.

## Winner announcement

Winners may be announced publicly — "The winner of December is … John Smith!" — **only with consent**.

- When an organization wins, the app asks its admins (on the Referral bonus page, never by email): *"You
  won December! May we announce you as **<person name>** / **<organization name>** / **a nickname** /
  **anonymously**?"* The answer is stored on the organization and reused for later wins; any admin can
  change it there at any time.
- Without consent (not answered, or "anonymously"): *"an organization from <country>"* (just "an
  organization" without a country), or the nickname when the organization opted into a public display name.
- Never emails; no amounts; counts only.

## Anti-abuse

- Same checks as referrals (normalized emails, disposable domains, same-payer, `referral.max_per_month`
  review queue — which also caps how fast a contest entry can grow without review).
- Contest-specific: winners are **reviewed before the prize starts** (a superadmin confirms the results of
  each period close; the job proposes, the superadmin approves — configurable to auto-approve below a
  threshold). Revocations within 60 days after the close that change the ranking revoke the prize grant
  (`status = revoked`) and re-award the next entry (optional).
- Excluded: superadmins' own organizations, organizations with a referral revoked for abuse in the last
  12 months.

## Rules / terms page

A public `/referrals/contest-rules` page generated from the config: periods, what counts, minimum, ties,
prizes, how long they last, review, exclusions, privacy, "we may change or end contests; prizes already
won are honoured". **Legal note**: prize promotions / sweepstakes / contests are regulated in some
jurisdictions (registration, "no purchase necessary", skill vs chance, tax on prizes). Ours is skill-based
(rank by results), the prize is service capacity with no cash value, and entry needs no purchase by the
entrant — but **it needs a legal review** before launch, and may need to be switched off per country
(config: `excludedCountries`).

## UI

- **Referral bonus page**: a "This month" rank card (own rank overall and in the country, count, gap to
  the next place, days left; last period's result; an active prize "2× until 31 Jan"), and the rules link.
  Meters' hint lines don't change.
- **Superadmin → Referral bonus → Contests**: config (enabled, periods, winners, multipliers, minimum,
  max multiplier, country source, excluded countries, auto-approve), the value check of the prize, and
  **Results**: per period and country, the ranking with counts and amounts, flags, Approve / Reject,
  revoke a prize.

## Data model

```sql
-- config: in referral_config.config.contests (one formula document)
--   {"enabled": false, "periods": {"month": {"winners": 1, "multipliers": [2], "minQualified": 3},
--                                  "year":  {"winners": 1, "multipliers": [4], "minQualified": 10}},
--    "scopes": ["overall", "country"], "maxMultiplier": 8, "autoApprove": false, "excludedCountries": []}

CREATE TABLE referral_contest (            -- one per period × scope (× country)
    id          UUID PRIMARY KEY,
    period      VARCHAR(5) NOT NULL,       -- month | year
    starts_at   TIMESTAMPTZ NOT NULL,
    ends_at     TIMESTAMPTZ NOT NULL,
    scope       VARCHAR(8) NOT NULL,       -- overall | country
    country     VARCHAR(2),                -- for scope = country
    status      VARCHAR(10) NOT NULL,      -- open | closing | proposed | approved | void
    config      JSONB NOT NULL,            -- the rules as of the start (frozen)
    UNIQUE (period, starts_at, scope, country)
);

CREATE TABLE referral_contest_entry (      -- materialized at close (live ranks are computed on read)
    contest_id  UUID REFERENCES referral_contest ON DELETE CASCADE,
    org_id      UUID REFERENCES organization ON DELETE CASCADE,
    country     VARCHAR(2),                -- frozen at period start
    qualified   INT NOT NULL,
    amount_minor BIGINT NOT NULL, currency VARCHAR(3),
    last_at     TIMESTAMPTZ,
    rank        INT,
    prize_multiplier NUMERIC(4,2),
    grant_ids   UUID[],                    -- the referral_contest grants
    PRIMARY KEY (contest_id, org_id)
);
-- + organization.contest_display_name (opt-in), entitlement_grant.source_kind 'referral_contest'
```

Live rank: `SELECT bonus_org_id, count(*) FROM referral WHERE status IN ('active','waiting','suspended')
AND activated_at in the period … GROUP BY bonus_org_id` (index on `(activated_at)`), cheap at today's
scale; cache per minute if needed.

## Jobs

- **Period close** in `referral.RunDue` (already hourly): when a period ended (UTC calendar, like billing),
  rank, write entries, status `proposed` (or `approved` with auto-approve), notify superadmins.
- **Approve** → create the prize grants (`valid_until` = end of the prize period), notify the winners,
  audit `referral.contest_won`.
- **Expiry** is free: `valid_until` already excludes expired grants in resolution; a sweep marks them
  `ended` for the Grants view.

## Notifications

Winner: "You won the January contest: 2× your Referral bonus until 28 Feb". Near the end of a period, to
entries within reach (opt-out): "2 more paying friends to take #1 this month". Superadmins: "January
results ready for review". Via the existing referral notices (email now, in-app inbox later).

## Phases

1. Config + live own rank on the Referral bonus page (no prizes) — measures interest.
2. Monthly overall contest with review and prize grants; the rules page.
3. Per-country scope, yearly contest, opt-in public top-10.
4. Weekly (if volumes allow), more places, auto-approve.

## Open questions

1. Multipliers and `minQualified` per period (examples 2× / 4× / 8×; min 3 / 10) — and whether a prize
   should be capped by ceilings or by its own `maxPrizeValue`.
2. Count `waiting` referrals (recommended yes) and `suspended` ones activated in the period (recommended
   yes, if not revoked)?
3. Country source once a real payment provider gives billing countries.
4. Legal review: which jurisdictions to exclude; wording of the rules page.
5. Public leaderboard at all (privacy vs motivation) — opt-in only, or own rank only?
6. Review workload: auto-approve below some prize value?

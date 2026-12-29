# Referral contests

Status: **implemented, switched off by default** (branch `feature/referral-contests`, migration
`0060_referral_contests.sql`). A continuation of the Referral bonus (`REFERRALS.md`): same referrals, same
grants, same editor. *Implementation notes* at the end list what was built, where it differs from the
design below and what is deferred.

> **Legal review is the superadmin's responsibility** (product owner's decision). The contests switch
> (`referral_config.config.contests.enabled`) is **off** by default. Turning it on in the Referral bonus editor
> requires the superadmin to tick *"I confirm the contest rules (shown at /referrals/contest-rules) were
> reviewed for the countries where we operate"* — the server refuses the save without it and records who
> confirmed and when, in the config and the audit log. See *Rules / terms page* for the flow. (This note is for
> us; it is not on the page.)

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
  (`status = revoked`) and, with the `reawardOnRevocation` setting on (the default), re-award the next entry;
  with it off the place stays vacant (see *Implementation notes*).
- Excluded: superadmins' own organizations, organizations with a referral revoked for abuse in the last
  12 months. **Decided**: organizations of the `SUPERADMIN_EMAILS` (genesis) account are **not** excluded —
  only accounts with a `platform_role` row count as superadmins here (product owner's decision; the genesis
  account is a bootstrap login, not a team role).

## Rules / terms page

A public `/referrals/contest-rules` page generated from the config: periods, what counts, minimum, ties,
prizes, how long they last, review, exclusions, privacy, "we may change or end contests; prizes already
won are honoured". **Legal note**: prize promotions / sweepstakes / contests are regulated in some
jurisdictions (registration, "no purchase necessary", skill vs chance, tax on prizes). Ours is skill-based
(rank by results), the prize is service capacity with no cash value, and entry needs no purchase by the
entrant; countries where it may not run are switched off with `excludedCountries`.

**Who reviews, and how it is enforced** (decided): the legal review is the **superadmin's responsibility**,
made explicit in the switch:

- **Switching on** (from off, or no contest config yet) shows an acknowledgement in the editor: *"I confirm the
  contest rules (shown at /referrals/contest-rules) were reviewed for the countries where we operate"*, with a
  **Preview the rules page** button that renders the page's rules from the editor's unsaved settings (the
  public page shows nothing while contests are off). Save stays disabled until it is ticked.
- The **server** refuses a save that turns contests on without `contests.confirmRulesReviewed: true` (400,
  validation error; nothing is saved — not even the settings sent along). The flag is input only, never
  stored. On success it stores `rulesReviewedBy` (the superadmin) and `rulesReviewedAt` in the contest config
  (server-owned, like `since`; the editor can't forge them) and writes the audit entry
  `referral.contest_rules_reviewed`.
- **Switching off** needs no acknowledgement; switching on again needs a new one.
- **Changing rules-relevant settings while on** (periods, places, multipliers, minimums, scopes, the stacking
  cap, auto-approve, re-award, excluded countries) shows a reminder in the editor — *"saving changes the public
  rules page; make sure the changed rules were reviewed…"* — but does not block (the change is in the audit
  log as `referral_bonus.updated`).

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
--    "scopes": ["overall", "country"], "maxMultiplier": 8, "autoApprove": false, "excludedCountries": [],
--    "reawardOnRevocation": true,
--    "since": …, "rulesReviewedBy": …, "rulesReviewedAt": …}   -- server-owned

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

Built (feature/referral-contests): phases 1–3 together, plus more places and auto-approve from phase 4.
**Deferred**: weekly contests, the "N more to take #1" email near a period's end, a scheduled AWS job (see
*Implementation notes*).

## Implementation notes

What was built (all phases 1–3 of the plan above, and part of 4):

- **Data** (`0060`, idempotent, `TestMigration0060`): `referral.confirmed_at` / `confirmed_country` — set
  when a referral leaves the hold (active, or waiting for a slot), never changed afterwards; backfilled from
  `activated_at` / `hold_until` and today's expected country. A friend counts in the period of
  `confirmed_at` ("the day the 30-day hold completes"; *not* `activated_at`, which a waiting referral gets
  only when a slot frees up — possibly months later). `organization.contest_announce` / `contest_person_name`
  / `contest_display_name` (consent + opt-in nickname), `entitlement_grant.source_kind 'referral_contest'`,
  `referral_contest` + `referral_contest_entry`.
- **Config** in the formula: `config.contests` (`ContestConfig`; absent = the defaults, off). `since` is set
  by the server when the switch goes on: the first contest is the **first full period that starts at or
  after it** (switching on on 29 December → the first monthly contest is January, the first yearly 2027), so
  there is never a partial contest; periods missed while off are not closed.
- **Counting**: statuses `active`, `waiting`, `suspended` and `ended` count once confirmed (open question 2:
  yes); only `revoked` takes a friend away. Excluded: organizations not active, organizations a superadmin
  admins (`platform_role`; the `SUPERADMIN_EMAILS` genesis account is not seen — **decided**: kept that way), organizations with a
  referral revoked by a superadmin (`reason = 'superadmin'`) in the 12 months before the period's end, and
  organizations of `excludedCountries` (they don't compete at all, not only per country).
- **Ranking** (`Rank`, `TestRankTiesAndMinimum`): as designed. Rule 2 is applied per tie group: when anyone
  in a group of equal counts was paid (partly) in another currency, the whole group skips to rule 3 —
  pairwise "fall back when currencies differ" isn't transitive. Shared places use standard competition
  ranking (1, 1, 3); each tied winner gets the place's multiplier.
- **Close** (`CloseDue`, in `referral.RunDue` — so wherever the referral job runs: the server's hourly
  renewal loop and `POST /admin/referrals/run`; AWS still has no scheduled job, see `REFERRALS.md`, "Where it
  runs"): every ended period from `since` on, catching up missed ones, one transaction per period under an
  advisory lock; a period with a `referral_contest` row is never closed again (`TestContestCloseAndPrizes`
  runs it twice). The **overall contest row is always written** (it marks the period closed); it awards
  prizes only while the overall scope is on. One country contest per country with entries. A contest
  without winners (nobody reached the minimum) is `approved` at once — nothing to review.
- **Review**: `proposed` → Approve (prizes start now, until the end of the period after the contest period) /
  Reject (nobody wins). `autoApprove` approves at the close unless a winner is **flagged**
  (`friends_elsewhere`: a country winner none of whose friends' paying organizations is in that country).
  Revoke a single prize any time.
- **Prize grants** (`syncContestGrants`): one `referral_contest` row per organization and feature,
  `delta = floor(Σ active 'referral' deltas × (M − 1))`, `M` = the best running monthly prize × the best
  running yearly prize (overall and country don't stack), capped at `maxMultiplier`; `valid_until` = the
  earliest end among the running prizes. Re-synced in `syncOrgBonus` (so it follows the bonus) and by the
  job for every prize holder (a monthly prize ending under a yearly one carries on within the hour). The
  ceiling clamps it with the rest of the referral bonus (no change to entitlement resolution needed).
  *Deviation*: no `grant_ids` on entries — the grant is per organization, entries keep `prize_status`,
  `prize_from`, `prize_until`.
- **Value check**: per currency and place, a prize is priced for an organization at the cap whose friends all
  pay the minimum (floored deltas per friend, clamped by what the ceiling leaves above the rate bonus and the
  step bonus) and refused above `referral.max_value_percent`; defaults: monthly 2× = 9.42 %, yearly 4× =
  28.25 % (35 % limit). Monthly × yearly stacked (8×, ≈ 66 %) is shown as a note, not refused — rare and
  bounded by `maxMultiplier` and the ceilings (`TestContestValueCheck`).
- **Revocations after the close** (`contestOnRevokedTx`, from `suspend(…, revoked)` — refunds, chargebacks,
  blocked invitees, superadmin): every non-rejected contest closed within **60 days** whose period contains
  the friend's `confirmed_at` and that has an entry of the organization is **re-ranked** with its frozen
  rules. A winner who no longer wins loses the prize (`revoked`). What happens to the prize is a setting,
  **`reawardOnRevocation`** (editor: "Re-award a prize lost to a revocation"; default **on**, absent = on, so
  contests closed before the setting existed behave as before). It is part of the contest's frozen rules, so a
  change applies to periods closed after it:
  - **on**: the new winner gets it (pending while the results are proposed, running at once when approved);
  - **off**: nobody gains from a re-rank — an entry without a prize doesn't get one, and a remaining winner
    keeps the worse of its awarded and its new place (#1 dropping to #2 gets #2's multiplier; #2 moving up
    keeps #2's). The place whose prize nobody holds any more is recorded in `referral_contest.vacant_places`
    (with re-award on that happens only when nobody else qualifies), shown on the Contests tab as *"Vacant: #1
    — a winner lost the prize to a revoked referral and nobody else got it"*, and in the re-rank's audit entry.
    The public rules page says *"…a winner who no longer wins loses the prize, and the place stays vacant"*
    instead of *"the prize may move to the next organization"*.

  `referral_contest_entry.prize_place` keeps the place a prize was awarded for (the rank can change in a
  re-rank). A prize holder left with no counted friend stays in the results (last, 0 friends, prize revoked)
  instead of disappearing. A prize a superadmin revoked or rejected stays so (`TestContestCloseAndPrizes`,
  `TestContestRevocationWithoutReaward`).
- **Consent / announcement** (`PublicName`, `TestPublicNameNeverAnEmail`): `person` (the answering admin's
  profile name, refused when it looks like an email), `organization`, `nickname`, `anonymous`; not answered =
  the opt-in nickname if set, else anonymous ("an organization from Israel", rendered by the client). A name
  containing "@" is never shown. Asked on the contest card of `/referrals` while the organization holds a
  pending or running prize and hasn't answered; changeable there any time.
- **Notifications**: the winner email (to the organization's admins, via the app mailer / log mailer) when a
  prize starts — it points to the Referral bonus page for the announcement question (never asked by email);
  superadmins get one email per closed period with results to review. The in-app notice is the contest card
  (no inbox yet).
- **API** (`openapi.yaml`): public `GET /referral-contests/rules`, `GET /referral-contests/leaderboard`
  (top 10 of the running period + the latest winners of approved, non-test contests; counts only, no
  amounts, never emails); member `GET /referral-contests/me`; admin `PUT /referral-contests/consent`;
  superadmin `GET /admin/referral-contests`, `GET /admin/referral-contests/standings`,
  `POST /admin/referral-contests/{id}/approve|reject`, `POST /admin/referral-contests/{id}/entries/{org}/revoke`,
  `POST /admin/referral-contests/close-now` (test payment provider only).
- **Web**: 🏆 for contests (🎁 stays the bonus). The contest card on `/referrals` ("You're #3 this month (5
  paying friends) · #1 in Israel · 4 more to reach #2 · 12 days left", prizes, the consent question); the
  public `/referrals/contest-rules` (rules from the config, top 10, past winners); contest rules in the
  Referral bonus editor with the prizes' value check; Superadmin → Referral bonus → **Contests** (live
  standings, results with Approve / Reject / Revoke prize, "Close period now (test)").
- The gap "N more to reach #2" is the count that **surely** passes the place above (difference + 1): a tie
  could still lose on the tie-breaks. **Decided** (product owner): this wording stays.

Deferred:

- **Weekly** contests (phase 4) — the code takes `month | year` only.
- The **"2 more paying friends to take #1"** email near a period's end (needs an opt-out setting).
- A scheduled AWS job (the referral job itself isn't scheduled there yet).
- Billing-country source (open question 3); per-country exclusion of only the country scope.
- An in-app inbox for the winner notice (the card on `/referrals` stands in).

### Trying it locally (fake payment provider)

1. Superadmin → Referral bonus → Bonus formula → **Contests**: tick "Contests are on", e.g. month 1 place,
   multiplier 2, at least 1 paying friend; tick the rules-review confirmation (Preview the rules page first);
   Save.
2. As Alice (an admin of "Alice Co", country set on Organizations), copy the referral link; as Bob, sign up
   through it, create an organization and pay a plan with the fake checkout; as superadmin, Referral bonus →
   Referrals → **Release hold** on Bob's referral.
3. Alice's `/referrals` shows the contest card: "You're #1 this month (1 paying friend) · #1 in Israel".
4. Superadmin → Referral bonus → **Contests** → **Close period now (test)** (month), then **Approve** the
   overall result: Alice's link limit grows by the friend's bonus again (2×), her card shows the prize and
   asks how to announce her; the answer shows on `/referrals/contest-rules` (test closes are left out of
   past winners; the live top 10 shows the name).

## Open questions

1. Multipliers and `minQualified` per period (examples 2× / 4× / 8×; min 3 / 10) — and whether a prize
   should be capped by ceilings or by its own `maxPrizeValue`.
2. Count `waiting` referrals (recommended yes) and `suspended` ones activated in the period (recommended
   yes, if not revoked)?
3. Country source once a real payment provider gives billing countries.
4. ~~Legal review~~ — decided: the superadmin's responsibility, confirmed when switching contests on (see
   *Rules / terms page*); exclusions via `excludedCountries`.
5. Public leaderboard at all (privacy vs motivation) — opt-in only, or own rank only?
6. Review workload: auto-approve below some prize value?

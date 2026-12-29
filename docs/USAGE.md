# Usage meters and the Referral bonus nudge

Status: **implemented** (branch `feature/usage-promo`). Builds on `REFERRALS.md` (the bonus formula, additive
grants) and `ENTITLEMENTS.md` (what a plan grants).

Every organization sees how much of its plan it has used ("2 of 5 campaigns") wherever the counted things
are listed or created, and is pushed — aggressively, but honestly — to **upgrade** or to **earn more for
free by inviting friends** (the Referral bonus).

## The endpoint

`GET /organizations/:id/usage[?campaign=<id>]` — any member of the organization; superadmins any
(`shared/service/usage`, route in `shared/httpapi/httpapi.go`, `openapi.yaml` schema `OrgUsage`).

```json
{
  "orgId": "…",
  "meters": {
    "maxShortURLs": {"used": 3, "plan": 25, "bonus": 10, "limit": 35},
    "storageMb":    {"used": 4, "plan": 100, "bonus": 0, "limit": 100, "usedBytes": 3145729},
    …
  },
  "campaign": {"used": 2, "plan": 5, "bonus": 0, "limit": 5},
  "nudgeThresholdPct": 0,
  "isAdmin": true
}
```

- **Meters** (entitlement field names): `maxShortURLs`, `maxCampaigns`, `maxLandingPages`, `maxRouters`,
  `maxApiTokens`, `maxSeats` (members + pending invitations, as the invitation route counts them),
  `maxNotificationSubscriptions`, `maxBrandProtections`, `storageMb` (MB rounded up; `usedBytes` exact).
  Each count is the same query the create path enforces, so 100 % means the next create is refused.
- `limit` = `plan` + `bonus` (what grants — Referral bonus, superadmin comps — add); `-1` = unlimited (then
  `plan` is `-1` and `bonus` 0, as entitlements say: a bonus adds nothing to unlimited).
- `?campaign=` adds **links in this campaign** against `maxUrlsPerCampaign` (404 when the campaign isn't
  the organization's).
- Not metered: `maxOwnedOrganizations` (per user, not per organization) and `maxQRCodesPerLink` (per link).
- **One round trip** for the counts (one `pgx.Batch`, next to the usual entitlement resolution), except
  notification subscriptions: the `notify` schema belongs to the notify module (its boundary test forbids
  other packages from querying it), so they come from `notify.CountSubscriptions`, one more small query.
- `isAdmin`: the caller administers the organization; **superadmins always count as admins** (member of it
  or not), so they get Upgrade / Invite, never "Ask an admin".

## The threshold

Platform setting `usage.nudge_threshold_pct` (System settings, *Usage meters: show Upgrade / Invite a friend
from, % used*), a whole percent 0–100, **default 0 = always**. A meter shows its buttons once this share is
used; a full limit always shows them, and the page's Create button becomes those buttons. The product owner
wants to be aggressive at the start and may raise it later (e.g. 80).

## The meter

`web/src/components/UsageMeter.tsx`, rules in `web/src/lib/usage.ts` (unit-tested):

- "2 of 5 campaigns", a thin bar (amber from 80 %, red when full), "🎁 +3 bonus" when grants add some.
- Buttons: **Upgrade** (→ `/plan`) and **🎁 Get more free — invite a friend** (→ `/referrals`; its tooltip
  says what a friend gives, from the formula: "+10 for each $1 a friend pays a month", "+1 for every $20 a
  friend pays a month", "free with 3 paying friends").
- Plain members see the meter with "Ask an admin of {org} to upgrade" instead of buttons: only admins pay
  or earn the bonus.
- Placed on: Links (and links in the selected campaign), Campaigns, a campaign's page, Pages, the router
  editor (new router), API tokens, Notifications, Organizations → Members/invite, Brand protection, the
  page editor (upload storage), and all together in a **Usage** card on `/plan`.
- Refused creates (`LimitNudge`, from the API's "… quota of N reached" / "… not available on plan" /
  "storage full" messages) and locked features (`LockOverlay`, `UpgradeOrInvite`: custom short codes,
  branded QR, QR statistics, password links) offer Upgrade, plus the invite when the bonus raises or
  unlocks that feature. Stats levels are not rewardable, so they offer Upgrade only.

### The honesty rule

The invite option appears **only** for a feature the **current** formula rewards — a rate above 0 in some
currency, or a milestone above 0 — and only while `referral.enabled` is on. It is derived from
`GET /referral-bonus` (`rates`, `milestones`, `enabled`), never hard-coded, so a superadmin's edit of the
formula changes the buttons at once. Seats are not rewardable by default, so the Members meter offers
Upgrade only.

## Promotion on the plan screens

- `/plan`: a dismissible (localStorage `lnkby.referralPromoDismissed`) **🎁 Get more for free: invite
  friends** card rendered from the formula ("Each friend who subscribes adds 10 short links, 0.5 landing
  pages … per $1 a month", milestones, minimum, cap); hidden while the program is off.
- After a payment (return from checkout, or an upgrade applied at once): "🎁 Know someone who'd use lnk.by?
  Invite a friend and get more for free →". No email.
- Build your own plan: "🎁 Or get some of this free: invite friends →" with the rewardable features the
  composer offers.

## The bonus icon

One icon, 🎁, everywhere the bonus is relevant: the avatar-menu item, the superadmin sidebar, the Referral
bonus page title, the bonus note, the "+N bonus" part of every meter, the invite button, the promo card,
the composer and after-payment lines, the limits grids ("🎁 1,000 + 300 bonus") and Grants. It comes from
`BONUS_ICON` (`web/src/lib/bonus.ts`) / `<BonusIcon />` (`aria-hidden`; the text next to it carries the
meaning), so it is identical everywhere.

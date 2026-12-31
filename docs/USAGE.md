# Usage meters and the Referral bonus nudge

Status: **implemented** (branch `feature/usage-promo`; hint lines, per-friends steps and the superadmin rule on
`feature/usage-promo-2`). Builds on `REFERRALS.md` (the bonus formula, additive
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
  `maxNotificationSubscriptions`, `maxBrandProtections`, `maxMonitoredHosts` (monitoring slots taken, over-quota
  ones included; docs/LINK_HEALTH.md), `storageMb` (MB rounded up; `usedBytes` exact),
  `assistantQuestionsMonthly` (AI assistant questions asked this calendar month, UTC; from `assistant_usage`),
  `conversionsMonthly` (conversions recorded this calendar month, UTC; from `conversion_usage`, docs/CONVERSIONS.md).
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

## Alerts at 80 % and 100 %

The alert job (docs/INBOX.md: every 15 minutes, and right after an action changed the organization) checks every active organization's meters with the same counts
(`usage.ForOrg`) and raises, for the organization's **admins**:

- `usage.high` (warning) when a meter is at 80–99 % of its limit: "Short links: 20 of 25 used";
- `usage.full` (problem) at 100 %: "Campaigns: 1 of 1 used — creating more is refused until the plan grows".

One alert per meter (the subject), so a meter going from 85 % to 90 % only refreshes the text; reaching 100 %
resolves `usage.high` and raises `usage.full`; freeing some up or upgrading resolves it. Unlimited meters and
limits of 0 (not on the plan) never alert. They appear in the inbox (bell) and reach `system.alert`
subscriptions (Slack, Teams…). In the inbox an alert offers **Upgrade** (→ `/plan`) and, for admins, the
**🎁 invite** when the current formula rewards that meter — the same honesty rule as the meters
(`offersInvite` in `web/src/lib/inbox.ts`, from `rewardableFields`). The server text never promises the
bonus.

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
  friend pays a month", "+1 for every 10 paying friends", "free with 3 paying friends"). With the default
  threshold 0 they show from 0 used (`meterActions`, tested).
- **The hint line** (`RewardHintLine`, text from `rewardLine` in `lib/usage.ts`): always visible under the
  meter, whatever the threshold — "🎁 +10 short links per $1 your friends pay a month", "🎁 +1 router for
  every $20 your friends pay a month", "🎁 +1 API token for every 10 paying friends", "🎁 Password-protected
  links with 10 paying friends". Admins only (members keep "Ask an admin"), only when the formula rewards
  the feature, not on unlimited meters; a link to `/referrals`. The same line follows Upgrade / Invite on
  locked features and refused creates (`UpgradeOrInvite`, `LockOverlay`, `LimitNudge`; `BonusHint` for
  the line alone).
- Plain members see the meter with "Ask an admin of {org} to upgrade" instead of buttons: only admins pay
  or earn the bonus.
- Placed on: Links (and links in the selected campaign), Campaigns, a campaign's page, Pages, the router
  editor (new router), API tokens, Notifications, Organizations → Members/invite, Brand protection, the
  page editor (upload storage), and all together in a **Usage** card on `/plan`.
- Refused creates (`LimitNudge`, from the API's "… quota of N reached" / "… not available on plan" /
  "storage full" messages) and locked features (`LockOverlay`, `UpgradeOrInvite`: custom short codes,
  branded QR, QR statistics, password links) offer Upgrade, plus the invite when the bonus raises or
  unlocks that feature. Stats levels are not rewardable, so they offer Upgrade only.

### Every limited screen (checked on `feature/usage-promo-2`)

| Screen / flow | Limit | Shows (admin) |
|---------------|-------|---------------|
| Links | `maxShortURLs`, links in the campaign | meter + Upgrade + 🎁 invite + hint; full → Upgrade/invite instead of Create; refused create → `LimitNudge` |
| Links → custom code | `customKeys` | 🔒 + Upgrade + 🎁 invite + "Custom short codes with 3 paying friends" |
| Link → password | `linkPasswords` | Upgrade + 🎁 invite + "Password-protected links with 10 paying friends" |
| Link → schedule / TTL | `maxTtlSeconds` | message "upgrade your plan" (not rewardable) |
| QR panel → branding | `customQR` (now the entitlement, not "any paid plan") | 🔒 + Upgrade + 🎁 invite + hint |
| QR panel → codes per link | `maxQRCodesPerLink` | at the limit: Upgrade (not rewardable) |
| QR panel → own refs | `customQRRefs` | text + hint only if a superadmin rewards it (0 by default) |
| Campaigns, a campaign's page | `maxCampaigns`, `maxUrlsPerCampaign` | meter + buttons + hint (campaign links: no hint, not rewardable) |
| Pages | `maxLandingPages` | meter + buttons + hint, full → buttons |
| Page editor uploads | `storageMb` | meter + buttons + hint; "storage full" → `LimitNudge` |
| Router editor | `maxRouters`, `smartRouting` | meter + buttons + hint; "conditional routing not available" → `LimitNudge` (invite only if rewarded) |
| API tokens | `maxApiTokens` | meter + buttons + "🎁 +1 API token for every 10 paying friends"; no API on the plan → Upgrade/invite + hint |
| Notifications | `maxNotificationSubscriptions` | meter + buttons + hint |
| Brand protection | `maxBrandProtections` (+ the `brandProtection` flag) | meter + buttons + "+1 brand protection for every 10 paying friends"; the flag → Upgrade |
| Link monitoring, link editor, create form | `maxMonitoredHosts` | quota line with 🎁 bonus; full or not on the plan → Upgrade / 🎁 invite (403 "monitored host quota of N reached" / "link monitoring is not available" → `LimitNudge`) |
| Organizations → Members / invite | `maxSeats` | meter + buttons + "+1 member for every 10 paying friends"; full → buttons |
| Analytics: QR scans tile, breakdown by source / QR | `qrStats` | Upgrade + 🎁 invite (+ hint in the overlay) |
| Analytics: stats levels, visitor period, history | `statsLevel`, `maxVisitorPeriodDays`, `statsHistoryDays` | Upgrade only (levels / retention aren't grants) |
| Audit log, API usage | `auditDays` | "Upgrade to see…" text (retention, not rewardable) |
| Plan | all | Usage card (meters with hints), promo card incl. per-friends steps and the step bonus |
| Help panel, Ask lnk.by | `assistantQuestionsMonthly` | not on the plan → "available on the <plan> plan or with the Referral bonus 🎁" + Upgrade/invite; quota reached (403 "assistant question quota of N reached") → Upgrade/invite in the panel |
| Settings → Conversion tracking, Analytics conversions | `conversionsMonthly` | used / limit this month on the settings page; not on the plan → "isn't included in your plan" + See plans; quota reached (403 "conversion quota of N a month reached") maps to the meter |
| Referral bonus | — | terms incl. steps and the step bonus; standing "step bonus +25 % included"; "3 more paying friends to +25 % on your whole bonus" |

### The honesty rule

The invite option and the hint line appear **only** for a feature the **current** formula rewards — a rate
above 0 in some currency, a milestone above 0, or a per-friends step above 0 — and only while
`referral.enabled` is on. They are derived from `GET /referral-bonus` (`rates`, `milestones`,
`perReferrals`, `stepBonus`, `enabled`), never hard-coded, so a superadmin's edit of the formula changes
them at once. Since 0059 every count- or on/off-limited capability the grant layer supports is rewarded by
default (seats too: +1 per 10 paying friends), so every such meter and lock offers the invite.

**Superadmins** always count as admins (`isAdmin`), member of the organization or not: they see Upgrade /
Invite and the hint lines, never "Ask an admin".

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

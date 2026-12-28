# Flows: random traffic splits and where visitors go next

Status: **traffic split implemented** (branch `feature/flows`). Ported from the unmerged
`feature/routing-stats` (December 2026).

## Random split: `rnd`

Conditions (CEL, `shared/service/routing`) may test `rnd`, a number in `[0, 1)`:

- **Once per visit and router.** `rnd` is a variable, not a function: the redirect computes it once before a
  router's branches are evaluated and every branch sees the same value. Branches are first-match, so a
  split is written cumulatively (A `rnd < 0.3`, B `rnd < 0.6`, the rest goes to the fallback) and gives exactly
  30 / 30 / 40. A draw per condition would give B 0.7 × 0.6 = 42%.
- **Sticky per visitor.** `rnd = SHA-256(visitor id | router id)` mapped to `[0, 1)`. The visitor id is a
  random 128-bit hex id in the first-party cookie **`lnk_v`** (1 year, `HttpOnly`, `SameSite=Lax`,
  `Secure` over HTTPS, path `/`). A returning visitor lands on the same branch.
- **Independent per router.** The router id is in the hash, so being in A of one router says nothing about
  another.
- **Cookie only when needed.** The cookie is set only when a router evaluated during the redirect has a
  condition that references `rnd` (`routing.UsesRnd`, ignoring string literals) and the request had no
  valid `lnk_v`. Without a cookie (first visit, blocked cookies) a fresh id is drawn for the request, so
  the split is still random, just not sticky.
- **Not the visitor code of the statistics.** `lnk_v` only decides the split. The anonymous visitor code in
  `click_event.visitor` (docs/CLICK_EVENTS.md, "Visitors") is computed from the IP address and browser with a
  rotating per-organization secret; the two are never combined.
- Same in the Lambda redirect (`aws/redirect`): the id is read from the request cookies (API Gateway's list,
  or a raw `Cookie` header) and the cookie is returned in the response's `Cookies`, next to a password
  link's unlock cookie.
- `rnd < 1` type-checks (cross-type numeric comparisons are enabled in the CEL env).
- A password-protected branch is still never resolved past (docs/LINK_PASSWORD.md): the split picks it, and
  the visitor is sent to `/go/<key>` of that link.
- Link-hub buttons (pick routers, `GET /landingpages/:id/buttons`) don't draw `rnd`: the call comes from the
  page's script, without the visitor's cookie. A `rnd` condition there sees `0`. The wizard is offered for
  smart routes (auto) only.

**Wizard.** The smart-route editor has *Split traffic (A/B)*: a share in percent per rule. Shares compile to
cumulative `rnd < x` conditions ANDed with the rule's other conditions (attribute rules, schedule). Rules
with the *same other conditions* split together, so `country == "IL"` rules split IL visitors among
themselves. Shares must add up to at most 100% per group; the remainder goes on to the next rules / the
fallback. The share is kept in `router_branch.condition_ui.split` so the form reopens (`web/src/lib/split.ts`).

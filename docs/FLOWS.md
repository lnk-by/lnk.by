# Flows: random traffic splits and where visitors go next

Status: **implemented** (branch `feature/flows`, migration `0048_flows.sql`). Ported from the unmerged
`feature/routing-stats` (December 2026): the traffic split essentially as designed there; flow counting rebuilt on
the click log ([CLICK_EVENTS.md](CLICK_EVENTS.md)) instead of that branch's counter tables (its migration 0042 is
an unused gap).

A *flow* answers "of the visitors who reached X, where did they go next?" for every **router** and every
**landing page**, automatically: nobody sets up a funnel. It also shows the result of a random **A/B split** of a
smart route: the split decides, the flow shows where the visits went.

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

## Flow model

A flow step is one visitor going from a **source** to an **exit**:

| source | what happened | exit |
|---|---|---|
| router | an auto router picked a branch inside the redirect | `link`: the picked short link |
| page | a visitor clicked a short link on the page | `link`: the clicked short link |
| page | a visitor clicked any other exit on the page (tel:, mailto:, WhatsApp/Telegram…, a plain URL, a menu dish link) | `url`: `id:<data-exit>` or the normalized link |

**Entries** of a router are the clicks that went through it; of a page, the clicks that opened it. **No exit** =
entries − exits (never below 0). On a page: visitors who left without choosing. On an auto router every visit has
an outcome; the difference is the visits no rule matched, which went to the link's own target (the router editor
has no separate default: the fallback is the link's own target).

A link-hub page's buttons come from a *pick* router, but they are page exits (the buttons are on the page), so a
hub's flow is its page's flow; only *auto* routers have a router flow.

## Storage: on the click log, no counters

Flows follow the click-log design (docs/CLICK_EVENTS.md): raw rows written by the redirect, every number computed by
a query when it is read, retention by dropping monthly partitions. No counter tables, no rollup.

**Click rows carry the flow (`click_event`, four nullable columns).** A click is an edge: how the visitor got to
the link, and where the link took them.

| column | set when |
|---|---|
| `to_router` | the link went through a router (the router was evaluated) |
| `to_page` | the link opened a landing page |
| `from_router` | a router picked this link inside the redirect (a *hop* row, below) |
| `from_page` | the click carried a valid `?from=p.<page id>` tag |

A **router hop is a click row of the picked link**: entry `L` → router `R` → link `M` writes `L` (`to_router = R`)
and `M` (`from_router = R`), in the same round trip (one Lambda invoke on AWS). A chain `L → R1 → M → R2 → N` writes
three rows (`M` has `from_router = R1, to_router = R2`). The hop row copies the entry's time, visitor code, country,
device and campaign tags; the QR ref and the page tag stay with the entry row.

**Exits that are not clicks go to a sibling raw table, `exit_event`.** A page's tel:/mailto:/messenger/URL exits are
not clicks of any short link, so putting them in `click_event` would make every click count, limit, export and
breakdown filter them out. The same goes for a router's *password-protected* branch: the redirect sends the visitor
to `/go/<key>` and that link's click is recorded when it opens (after the password), so a hop row would count it
twice. `exit_event (ts, org_id, src_kind, src_id, exit_kind, exit_id, label)`: humans only, index `(src_id, ts)`.

**Why columns plus a sibling table, and not one or the other.** The columns cost nothing on ordinary clicks (NULLs
live in the row's null bitmap, which click rows already have), keep "a hop is a real visit of the picked link"
true for every existing statistic (its totals, limits, breakdowns and exports include visits that came via the
router, as the old design intended), and let a flow's entries and exits come from the same rows with the same
filters (bots, org, range, zone). A sibling table for everything (hops included) would duplicate the click data
the hop row already has; columns for everything would put non-clicks into the click log. The sibling table is
partitioned and retained exactly like `click_event`, so the operations story stays one story:

* **Partitions:** `click_ensure_partition` creates the month's partition of both tables (`exit_event_yYYYYmMM`).
* **Retention:** the click job drops a month's `exit_event` partition in the transaction that drops its
  `click_event` partition (both locked, recounted, dropped).
* **Archive:** an organization's archive file of a month (`clicks/YYYY/MM/org-<id>.jsonl.gz`) holds its exit rows
  after its clicks, as lines with an `exit` object and no `key`; `click_archive.exits` records the count, and the
  verification checks both counts. Click lines carry the four flow columns.
* **Deletion:** a link's click rows go with the link (the existing `shorturl` trigger). Deleting a page or a router
  deletes its exit rows, moving one to another organization moves them (triggers on `landingpage` and `router`);
  organization deletion also deletes them explicitly. Click rows that name a deleted page or router keep the id
  (they are clicks of links that still exist).
* **Not stored:** the `lnk_v` cookie id, labels of router branches (read from the router when reported), any
  per-visit journey id.

Indexes: none added to `click_event`. A flow report reads one organization's rows in the range through the
existing `(org_id, ts)` index and filters on the flow columns; the platform view (superadmin) reads the range. If
reports get slow at volume, a partial index `(to_router, ts) WHERE to_router IS NOT NULL` (and the same for the
other columns) is the first step; a flow rollup is not needed before the click rollup is (CLICK_EVENTS.md, "Hourly
rollup (deferred)").

## Recording

### Router hops (server-side)

`router.ResolveURL` returns, besides the URL, the entry's `ToRouter`/`ToPage` and the hops it took (`stats.Hop`:
router, picked key, branch label, the picked link's own `ToRouter`/`ToPage`, and `Protected`). Both redirects (the
standalone server and `aws/redirect`) now record the click **after** routing and pass these in the `stats.Event`.

**Click limits are not applied on a hop.** The picked link is loaded with `shorturl.LoadActive` (active and within
its validity window), not with the limit check: the visitor's click was admitted by the entry link, and failing
the redirect half-way would be worse than over-counting the picked link. The hop row still counts toward that
link's limits when it is opened directly (limits count human rows).

Bots: a bot's hop is a bot row of the picked link (shown separately and not counted against limits, as for any
click); a bot's protected hop writes nothing. Flow reports read humans only.

### Page exits that are short links: `?from=p.<page id>`

A published page tags its short-link exits with `from=p.<page uuid>`. The redirect parses it with the other
tracking parameters (`qr`, `ref`, `utm_*`). It is **consumed and never forwarded**: UTM passthrough
(docs/UTM.md) forwards only `utm_*`. Only `p.` is accepted from a client; router flows are recorded server-side
only. The tag is validated in the insert itself: `from_page` is kept only if the page is **active** and its
organization **equals the clicked link's** (NULL never matches). Otherwise the column is NULL and the click counts
normally, so a page can't claim another organization's links.

Link-hub buttons get the tag server-side (`GET /landingpages/:id/buttons`).

### Page exits that are not short links: beacon

Every published page has one script, added before `</body>` at bake time (`layouts/_flow.gohtml`; not in the
editor's preview, and inert inside an iframe). On a click (and middle click) of a link:

- a short link (same-origin `/go/<key>`, or under `SHORT_URL_BASE`, baked into the page) gets the `from` tag;
- a link to one of the page's own language variants is ignored (public, or a private page at `/p/<key>/`);
- anything else keeps its real address, and the page sends
  `navigator.sendBeacon(API + "/landingpages/<id>/exit", {"id", "href", "label"})` as `text/plain` (no CORS
  preflight).

The interstitial's auto-redirect calls `lnkFlow.exit()` too, so a splash page's forward counts as an exit.

`POST /landingpages/:id/exit` (public) always answers 204 and ignores: bots/crawlers (the stats bot check plus the
preview crawler list, and an empty user agent), more than 30 beacons a minute per client address (in-process
limiter, like the other public limiters), bodies over 4 KB or not JSON, unknown/inactive pages, and non-exit
schemes (`javascript:`, `data:`, relative links…). The exit id is `id:<id>` when the link has a stable
`data-exit`, else the link with lower-cased scheme and host (255 characters max); the label (aria-label, title or
text, 64 characters) is kept for display. Each accepted beacon is one `exit_event` row.

### Older pages

Pages baked before this release have no script, so their non-short exits and untagged short-link exits are not
recorded (clicks of short links still count as clicks, just not as exits). **Re-save the page** (the editor's Save
re-bakes it). There is no re-bake-on-deploy mechanism; a one-off "republish all pages" job is a possible follow-up.

**A router's targets are its own organization's links.** A routed visit is a click of the picked link (its
statistics and click limits), so every branch target and the default target must be an active link of the
router's organization: saving a router that points elsewhere (another organization's link, a guest link)
is refused with 400. The API's org-scoped key check already refused this for org members; the service
check also covers superadmins, whom the API doesn't limit to one organization. A router saved before
this rule keeps working, and its report still counts such exits (below).

## Report

`GET /stats/flows/{router|page}/{id}?from&to&tz[&format=csv]`: org-scoped like `/stats/summary` (`X-Org-Id`, or
`platform=1` for a superadmin); a source outside the organization is 404. Plan gating as other analytics: the
history window clamps `from`, per-day series need statsLevel 2. `keys` is refused (400); `campaign` is accepted for a
router only (below), a page's is refused (400): a page exit can't be traced back to the visit that opened the page
without a visit id (see Deferred).

### Campaign filter (routers)

`?campaign=<id>|none` narrows a router's flow to the visits that entered through links of that campaign (or of no
campaign): the entry link's *current* campaign. Entries are the router's entry rows of those links. A hop row is a
copy of its entry row (same instant, visitor code, country and device, see Router hops), so a hop counts when such an
entry row exists (`routerCampaignSQL`); a protected branch's `exit_event` row has no visitor code and is paired by
the instant alone. Two visits through the same router at the same microsecond, from the same visitor code, country
and device, can't be told apart (counted for both campaigns if their links differ). Web: a Campaign picker on a
smart route's flow page (shown when the organization has campaigns).

Computed by one query over the raw rows (`stats.FlowOf`, `flowSQL`): the organization's human click rows in the
range with `to_X = id` (entries) or `from_X = id` (link exits, grouped by key), plus the source's `exit_event` rows
(grouped by exit), each per local day in the viewer's zone (`ts AT TIME ZONE tz`), like the summary.

Returns `entries` (+ per local day), `entryLinks` (the links that open it now), `exits[]` (`kind`, `id`, `label`,
`target` for links, `clicks`, per-day `byDay`), `exited`, `noExit`. A router lists every current branch in branch
order (0 if never taken), then other links it sent visits to (a removed branch, a protected one). A page lists its
exits busiest first; past 100 URL exits the rest are summed as `(other)` (they come from a public beacon). Labels:
a router branch's current label; a URL exit's latest label in range. CSV: `date,exit_kind,exit,label,clicks` per day
plus `(entries)` and totals.

Web: **Analytics → Flows** (`/analytics/flows`) lists smart routes and pages; `/analytics/flows/:kind/:id` shows the
tiles (entries, exited, no exit), the exit table with % of entries, a chart of entries and the top exits over time,
and CSV export. Linked from the smart-route editor and the page editor.


Entries are filtered by the click rows' own organization; exits by the source alone (the report has already
checked that the router or page belongs to the caller's organization). An exit row belongs to the picked
link's organization, which for an old router may be another one or none.


**On a link's analytics page.** A link's own Analytics page (the analytics icon on the Links page) shows, below
its dashboard, the flow of the link's route and of its landing page when it has them, with their own date range
and a link to the full flow page. A route or page shared by several links counts them all, and says so.

## Deferred

- **Visit / journey id and multi-step funnels.** Each step is recorded on its own (router → link, page → exit).
  Chaining steps (entry → page → exit → next page …) needs a visit id carried along (in the `from` tag or the page
  URL) and stored on the rows. With it, flows could also be narrowed by campaign (the entry link's).
- **Campaign filter on a page's flow report.** Routers have it (Report, "Campaign filter"); page exits need the
  visit id above. Until then: one entry link and page per campaign.
- **A/B winner by downstream outcome.** The split report shows where visits were sent; picking a winner needs what
  happened after (a page exit, a conversion) attributed back to the branch: needs the visit id.
- **Conversion tracking** is built (docs/CONVERSIONS.md); for the A/B winner above, its click id (on the entry
  link's click only today) must be carried through router hops to the branch.
- A re-bake job for pages published before exit tracking.
- A shared rate-limit store for the beacon when the API runs on many instances.
- `rnd` for link-hub buttons (the buttons call would need the visitor cookie).

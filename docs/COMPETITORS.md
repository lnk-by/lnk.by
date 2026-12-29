# lnk.by vs competitors — features, prices, and what to build next

Date of research: 2026-12-20. Competitor data comes from official pricing pages where they could be read
(Bitly, Dub, Short.io, Rebrandly) and from third-party aggregators where they could not (TinyURL, BL.INK,
QR Code Generator PRO, Linktree). Aggregator figures are marked **(unconfirmed)**. Prices are USD per month unless
stated otherwise. "Annual" means the per-month price when billed yearly.

---

## 0. What lnk.by has: built vs designed

### Built (merged on `main`, up to #169)

| Area | What exists |
|---|---|
| Links | Short links, custom keys (gated by plan), validity window (`valid_from` / `valid_until`), total, daily and hourly click limits, bulk operations in the Links list, share channels |
| Campaigns | Campaigns that group links, with a per-plan quota of campaigns and links per campaign |
| QR codes | Several QR codes per link, each with its own `ref` so scans are attributed per code (custom refs gated). Designs: colours, logo, frame, dot style (a logo is gated). QR scans vs link clicks over time (`qr_stats`) |
| Landing pages | 11 layouts: landing, links, link hub, menu (restaurant), splash, visit card, event, form, language chooser, plus interstitial and language-bar partials. WYSIWYG page editor, page picker, templates with defaults, form relay (server-side forwarding of form posts) |
| Polyglot pages | One page in several languages, with a language bar, auto-select by `Accept-Language`, RTL layouts, and editor language tabs |
| Smart routing ("router") | A page-less decision station: ordered branches with **CEL** conditions on `os`, `device`, `browser`, `country`, `lang`/`langs`, `hour`, `now` (day of week, time zone). Generalises geo, device, language and time targeting |
| Safety | Brand / short-code protection (requests + superadmin review), URL risk screening (homograph and typosquat heuristic, Google Web Risk adapter, cached verdicts), blocked-attempt counter with auto-block, fraud-trend chart, moderation console with filters and bulk actions |
| Link previews | Crawler-aware Open Graph cards: the target's title/description/image are fetched, the image re-hosted and resized, and served to messenger/social bots |
| Analytics | Totals/day/hour by plan level (enforced server-side), referrers, countries, devices/OS/browsers, `?ref=`, `utm_source`/`utm_medium`/`utm_campaign` breakdown, QR vs link and per-QR-code scans, comparison of links, platform-wide stats for superadmin, per-plan history retention with purge, export as CSV / JSON / ZIP |
| API | REST API with org-scoped API tokens (`lnk_…`, hashed, plan-gated count and TTLs), OpenAPI docs |
| Teams | Organizations, members with admin/member roles, sealed-context invitations, seat limits, superadmin. Org deletion with content-move safety |
| Plans / entitlements | A capability tree: 4 tiers plus per-org, per-member and per-user overrides; superadmin plan-catalog UI; ~25 capability fields enforced server-side |
| Auth | Local email+password, passwordless one-time code, Google / GitHub / Facebook OAuth (stdlib, no Cognito needed); Cognito/JWT, API-key and dev modes also supported |
| i18n | UI in English, Russian and Hebrew (full RTL) |
| Chrome extension | Shorten the current tab and get a QR code (works with `local`/`dev` auth; Cognito handoff not done) |
| Deployment | One Go binary that serves API + UI + redirects, plus PostgreSQL; or AWS Lambda. Configurable client-IP / trusted proxies, edge-geo header, per-org country hint |

### Designed or stubbed, not built

| Item | Status |
|---|---|
| **Billing** (`docs/BILLING.md`) | Design only: per-currency prices, monthly/annual, custom plans built from priced features, special plans, personal prices, promo codes, trials, pluggable payment providers + fake provider. **No payment provider: nobody can pay today.** |
| **Custom domains** | "Coming soon" stub in the menu. **Not built.** |
| **Private server** | "Coming soon" stub. Setup wizard planned (`docs/SETUP.md`), not built |
| UTM passthrough | Backlog: the redirect consumes `utm_*`/`ref`/`qr` and does not forward them to the target |
| Server-rendered i18n (emails, server pages) | Phase I8, pending |
| Analytics backlog | Unique visitors, city/region, public shareable stats page, scheduled email reports, conversions/funnels |
| Async click stats | Backlog (stats are written on the redirect hot path) |
| Slack | Hidden until built |

### Not designed at all (gaps found in this comparison)

Password-protected links, A/B (weighted) split testing, conversion tracking / pixels, webhooks, bulk create
from CSV, mobile app deep links (OS routing exists, but not app-scheme deep links with store fallback),
editable custom link previews (OG override), link cloaking, folders/tags, SSO/SAML, audit log, integrations
(Zapier/Make, Slack), public stats pages, browser extensions for Firefox/Edge, mobile app.

---

## 1. Feature comparison

Legend: ✓ = yes, ✗ = no, ◐ = partial, $ = paid plans only (lowest tier in brackets), ? = could not confirm.
"lnk.by" = what is **built** on main today; designed-only items are marked "designed".

| Feature | lnk.by | Bitly | Dub | Rebrandly | Short.io | TinyURL | BL.INK | QR Code Gen PRO | Linktree | Shlink (self-host) | YOURLS | Kutt |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| Free tier | ✓ (25 links) | ✓ 5 links/mo, ads | ✓ 25 links/mo | ✓ 10 links/mo | ✓ 1,000 links | ✓ | ✗ (trial) | ✗ (trial) | ✓ | free OSS | free OSS | free OSS |
| Custom back-half (key) | $ (Starter) | ✓ (quota) | ✓ | ✓ | ✓ | ✓ | ✓ | n/a | n/a | ✓ | ✓ | ✓ |
| **Custom domains** | ✗ (stub) | $ (Core: 1) | ✓ (3 free) | ✓ (1 free) | ✓ (5 free) | $ | ✓ | ? | $ | ✓ multi | ✓ single | ✓ multi |
| Link expiry by date | ✓ | ? | $ | $ (Professional) | $ (Pro) | ? | ✓ | ✗ | ✓ scheduling ($) | ✓ | plugin | ✓ |
| Click-limit expiry | ✓ (total/day/hour; day/hour buggy) | ✗ | ✗ | ✗ | $ (Pro) | ✗ | ? | ✗ | ✗ | ✓ max visits | plugin | ✗ |
| Password-protected links | ✗ | ✗ | $ (Pro) | $ (Professional) | $ (Pro) | ? | ? | ✗ | ✗ | ✗ | plugin | ✓ |
| Geo targeting | ✓ (router) | ◐ | $ (Pro) | $ (Professional) | $ (Hobby) | ✗ | ✓ | ✗ | ✗ | ◐ | ✗ | ✗ |
| Device/OS targeting | ✓ (router) | ◐ | $ (Pro) | $ (Professional) | $ (Team) | ✗ | ✓ | ✗ | ✗ | ✓ (Android/iOS) | ✗ | ✗ |
| Language / time-of-day targeting | ✓ (CEL: lang, hour, weekday, tz) | ✗ | ✗ | ✗ | ✗ | ✗ | ? | ✗ | ✗ | ◐ (language) | ✗ | ✗ |
| Expression rules (arbitrary AND/OR) | ✓ CEL | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ◐ (AND of conditions) | ✗ | ✗ |
| A/B split testing | ✗ | ✗ | $ (Business) | ✗ | ◐ | ✗ | ? | ✗ | ✗ | ✗ | ✗ | ✗ |
| App deep links | ◐ (OS routing only) | $ (Premium) | $ (Pro) | $ (Growth) | $ (Team) | ✗ | ✓ | ✗ | ✗ | ◐ | ✗ | ✗ |
| Custom link preview (OG) | ◐ (auto-fetched, not editable) | ✗ | $ (Pro) | ? | ✓ | ✗ | ? | ✗ | ✓ SEO ($) | ✗ | ✗ | ✗ |
| Link cloaking | ✗ | ✗ | $ (Pro) | ✗ | $ (Pro) | ✗ | ? | ✗ | ✗ | ✗ | plugin | ✗ |
| QR codes | ✓ | ✓ (2/mo free) | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ (core) | ✓ | ✓ | plugin | ✗ |
| Branded QR (logo, colours) | $ (Starter) | $ (Core) | ✓ | ✓ | ✓ | ✓ | ? | ✓ | ◐ | ◐ | ✗ | ✗ |
| Several QR codes per link, scans per code | ✓ (unique) | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ◐ (one per code) | ✗ | ✗ | ✗ | ✗ |
| Landing pages / link-in-bio | ✓ 11 layouts + WYSIWYG | ✓ (2–20 pages) | ◐ (AI landing pages, Partners) | ✓ link galleries | ✗ | ◐ | ✗ | ✓ (QR landing types) | ✓ (core) | ✗ | ✗ | ✗ |
| Restaurant menu / vCard / event / form pages | ✓ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✓ (vCard, menu, PDF…) | ◐ | ✗ | ✗ | ✗ |
| Multi-language (polyglot) pages | ✓ (unique) | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ◐? | ✗ | ✗ | ✗ | ✗ |
| Phishing / malware screening | ✓ (heuristic + Web Risk) | ✓ (internal) | ✓ (internal) | ✓ | ✓ | ✓ | ✓ | ✗ | ✓ | ✗ | ✗ | ◐ (Google SB opt.) |
| Brand / short-code protection | ✓ (unique as a product) | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ |
| Analytics: referrer, geo, device | ✓ | ✓ (city/device: Premium) | ✓ | ✓ | ✓ | $ | ✓ | ✓ | $ | ✓ | ◐ | ◐ |
| UTM builder | ✗ (UTM *breakdown* only) | $ (Core) | ✓ | ✓ | ✓ | ? | ✓ | ✗ | ✓ | ✗ | ✗ | ✗ |
| UTM breakdown in reports | ✓ | ✓ | ✓ | ✓ | ✓ | ? | ✓ | ✗ | ✓ | ✗ | ✗ | ✗ |
| City-level geo | ✗ | $ (Premium) | ✓ | ? | $ (Team, targeting) | ? | ✓ | ? | ? | ✓ | ✗ | ✗ |
| Unique visitors | ✗ (backlog) | ✗ | ✓ | ✓ | ✓ | ? | ✓ | ✓ | ✓ | ✓ (bots excluded) | ✗ | ✗ |
| Compare links | ✓ | ✗ | ◐ | ◐ | ◐ | ✗ | ✓ | ✗ | ✗ | ✗ | ✗ | ✗ |
| Export (CSV/JSON) | ✓ CSV/JSON/ZIP | $ | ✓ | $ scheduled (Professional) | $ S3 raw (Enterprise) | ? | ✓ | ✓ | $ | ✓ API | ✗ | ✗ |
| Conversion tracking | ✗ | ✗ | $ (Business) | $ (Professional) | ✓ (50/mo free) | ✗ | ✓ | ✗ | ◐ (commerce) | ✗ | ✗ | ✗ |
| Webhooks | ✗ | ? | $ (Business) | $ (Professional) | ✓ | ✗ | ✓ | ✗ | ✗ | ✓ (RabbitMQ/Mercure/Redis) | ✗ | ✗ |
| API | ✓ (tokens: Starter+) | ✓ (1k req/mo free) | ✓ | ✓ | ✓ | $ | ✓ | $ (Advanced) | ✗ | ✓ | ✓ | ✓ |
| Bulk create (CSV) | ✗ | $ (Growth) | ✓ | ✓ | ✓ | $ (Bulk plans) | ✓ | $ (Advanced) | ✗ | ✓ (CLI/API) | plugin | ✗ |
| Teams, roles | ✓ (Free: 2 seats) | $ (Enterprise) | ✓ (RBAC: Business) | $ (Professional) | $ (Team) | ? | ✓ | $ | ✗ | ✗ | ✗ | ✗ |
| Several orgs per user | ✓ | ✗ | ✓ workspaces | ✓ workspaces | ✓ (Enterprise: teams) | ✗ | ✓ | ✗ | ✗ | ✗ | ✗ | ✗ |
| SSO / SAML | ✗ (social login only) | $ Ent. | $ Ent. | $ Ent. | $ Ent. | ? | ✓ | $ Ent. | ✗ | ✗ | ✗ | ✗ |
| Browser extension | ✓ Chrome | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✗ | ✗ | ✗ | ✓ (bookmarklet) | ✓ |
| UI languages | ✓ en/ru/he + RTL | several | en | several | several | en | en | many | many | en (+community) | many | several |
| Self-hosted option | ✓ single Go binary + Postgres (wizard not built) | ✗ | ✓ AGPLv3 core (heavier stack: Next.js, MySQL/PlanetScale, Redis, Tinybird) | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✓ PHP | ✓ PHP | ✓ Node+Redis |
| Affiliate / partner program | ✗ | ✗ | ✓ (Dub Partners, $90+) | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ |
| AI features | ✗ | ◐ | ◐ (AI landing pages, MCP server) | ◐ (AI scheduling) | ◐ (AI credits) | ✗ | ✗ | ✗ | ◐ | ✗ | ✗ | ✗ |
| Can a customer pay? | ✗ (billing designed only) | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | n/a | n/a | n/a |

Notes on the table:
- Bitly "Redirects (links/QR)" counts editable destinations, not routing rules; its page does not clearly show geo/device routing, hence ◐.
- BL.INK: `bl.ink/pricing` now answers **301 to loftware.com/products/connected-packaging** (observed 2026-12-20): BL.INK appears to have been absorbed into Loftware's packaging product. Its column is from aggregators and older data — treat it as legacy.
- Cells marked ? were not confirmed from an official source.
- The paid-tier cells for Bitly, Dub, Rebrandly and Short.io come from their official pricing pages. Cells for TinyURL, BL.INK, Linktree and the
  self-hosted tools, and the rows not on any pricing page (custom OG preview, phishing screening, browser extension, UI languages, Shlink
  webhooks/max-visits, Kutt Safe Browsing), are based on general product knowledge and secondary reviews. Spot-check them before
  publishing this table.

---

## 2. Price table

| Product | Plan | Monthly | Annual (per month) | Main limits | Source / confidence |
|---|---|---|---|---|---|
| **lnk.by (placeholder)** | Free | $0 | — | 25 links, 1 campaign, 3 pages, 1 router, 2 seats, 1 QR/link, 30-day stats, no API tokens | `shared/db/create.sql` |
| | Starter | $9 | — (annual not built) | 500 links, custom keys, 25 pages, 10 routers, 5 seats, 5 QR/link, branded QR, 365-day stats, 2 API tokens | same |
| | Pro | $29 | — | 10,000 links, 250 pages, 100 routers, 25 seats, brand protection, 25 QR/link, 730-day stats, 10 API tokens | same |
| | Enterprise | $99 | — | unlimited everything | same |
| **Bitly** | Free | $0 | — | 5 links/mo, 2 QR/mo, 2 pages, ads | official |
| | Core | — (annual only) | $10 ($120/yr) | 100 links/mo, 5 QR/mo, 30-day history, 1 custom domain | official |
| | Growth | $35 (unconfirmed) | $29 ($348/yr) | 500 links/mo, 10 QR/mo, 120-day history, bulk 100 | official (annual); monthly from aggregators |
| | Premium | $300 (unconfirmed) | $199 ($2,388/yr) | 3,000 links/mo, 200 QR/mo, 1-yr history, deep links, city/device data | official (annual) |
| | Enterprise | custom | custom | users, SSO, 2-yr history | official |
| **Dub** | Free | $0 | — | 25 links/mo, 1K events/mo, 3 domains, 1 user, 30-day retention | official |
| | Pro | $30 / $60 | $27 / $54 | 1K / 5K links/mo, 50K / 150K events, 10 domains, 3 users, 1-yr retention | official |
| | Business | $90 / $180 | $81 / $162 | 10K / 25K links, 250K / 600K events, 100 domains, 10 users, 3-yr; A/B, conversions, webhooks, RBAC | official |
| | Advanced | $300–$900 | $270–$810 | 50K–300K links, 1M–3.5M events, 250 domains, 20 users, 5-yr | official |
| | Enterprise | custom | custom | SSO, audit logs | official |
| **Rebrandly** | Free | $0 | — | 10 links/mo, 10 QR/mo, 100 clicks/mo tracked, 30-day history, 1 domain | official |
| | Essentials | ~$11 | ~$8 | 250 links/mo, 10K clicks, 3-month history, 2 domains | official page; monthly vs annual not labelled — **unconfirmed mapping** |
| | Professional | ~$32 | ~$22 | 1,500 links/mo, 25K clicks, 6-month history, routing, conversions, password links | same caveat |
| | Growth | ~$149 | ~$104 | 3,500 links/mo, 150K clicks, 1-yr history, deep links | same caveat |
| | Enterprise | custom | custom | SSO/SCIM, 2-yr history | official |
| **Short.io** | Free | $0 | — | 1,000 links total, 50K tracked clicks/mo, 5 domains, 1 user | official |
| | Hobby | $5 | ~17% off (unconfirmed) | 2,500 links, 100K clicks, country targeting | official (monthly) |
| | Pro | $18 | ~17% off (unconfirmed) | unlimited links/clicks, password, expiry, cloaking | official |
| | Team | $48 | ~17% off (unconfirmed) | unlimited users, deep links, city targeting, SLA | official |
| | Enterprise | $148 | — | SSO, raw export to S3, dedicated IP | official |
| **TinyURL** | Free | $0 | — | basic | |
| | Pro | $11 (unconfirmed) | $9 (unconfirmed) | ~125 links/mo | aggregators conflict ($9.99–$16) |
| | Bulk 50K | $83 (unconfirmed) | $69 (unconfirmed) | 50K links/mo, links expire after 90 days unless renewed | aggregators |
| | Enterprise | — | ~$333 ($3,999/yr, unconfirmed) | | aggregators |
| **BL.INK** (legacy) | Expert+ / SMB / Team / Business | $48 / $99 / $299 / $599 (unconfirmed) | — | 1 / 1 / 5 / 10+ domains, 21-day trial | aggregators; official page now redirects to Loftware |
| **QR Code Generator PRO** | Starter / Advanced / Professional | ~$5 / ~$12.50 / ~$37.50 (2025 data, **unconfirmed**) | Advanced and Professional annual only | 2 / 50 / 250 dynamic QR codes; 10K / unlimited / unlimited scans; 1 / 2 / 5 users | official page shows limits but prices are blank (geo-priced, EUR) |
| **Linktree** | Free / Starter / Pro / Premium | $0 / $9 / $17 / $35 (aggregators) | $0 / $7 / $14 / $30 | link-in-bio; analytics depth and commerce fees by tier | aggregators (Nov 2026); official page shows no prices |
| **Shlink / YOURLS / Kutt** | self-hosted | $0 (+ hosting) | — | no limits; no teams, no landing pages | OSS |

### Our placeholder prices vs the market

- **Free (25 links, no API, 1 QR/link)** — about Dub's (25 links/mo) and far above Bitly (5/mo + ads) and Rebrandly (10/mo).
  But Short.io gives 1,000 links and 5 custom domains for free. Our free tier is fine; the missing **custom domain** is the
  problem, not the link count. Our 25 is a *total* cap while Dub's is *per month* — check which one we mean in marketing.
- **Starter $9** — in the market's entry band ($5 Short.io Hobby, $8–11 Rebrandly, $10 Bitly Core, ~$9 TinyURL). For 500 links +
  routing + 25 pages + 5 seats it is **generous**: Bitly charges $199/mo before it offers deep links and city data,
  Rebrandly charges ~$22–32 for routing. Room to go to **$12–15**, or keep $9 as an annual-only price.
- **Pro $29** — matches Bitly Growth ($29 annual) and Dub Pro ($30), and below Rebrandly Professional's monthly ~$32. With 10,000
  links, 25 seats and brand protection it is **underpriced** compared to Dub Business ($90 for 10K links, 10 users).
  Consider ~$39–49, or split into Pro ($29, fewer seats) + Business ($79–99).
- **Enterprise $99 "unlimited everything"** — this is the riskiest number. Bitly Premium is $199–300 and still capped (3,000 links/mo);
  Dub's Advanced is $300+. An uncapped $99 plan invites abuse and leaves money on the table. Make Enterprise "contact us" (custom
  plans from `docs/BILLING.md` fit exactly here), and add a capped **Business ~$99**.
- **Annual discount** — the market gives 10% (Dub), ~17% (Short.io, "2 months free"), up to 18–30% (Rebrandly, Bitly). `BILLING.md`'s
  annual discount should land around **17–20%** ("2 months free" is the easiest message).
- **Usage meters** — competitors meter *links per month* and *tracked clicks/events per month*, not total links. We meter totals.
  Adding a monthly tracked-clicks cap protects margins on the redirect hot path (DB write per click).
- **Trials** — Dub 14 days, Rebrandly 14, Short.io 7, BL.INK 21. Ours is designed in `BILLING.md`, not built; 14 days is the norm.
- **Self-hosted licence** — no direct price comparison: Dub self-host is free AGPL; Shlink/YOURLS/Kutt are free. A paid licence has to sell
  on what the free ones lack (teams, landing pages, routing, polyglot, QR per-code analytics), not on hosting.

---

## 3. Where lnk.by stands

### Ahead (built and rare or unique)
1. **Rule engine**: CEL conditions over OS, device, browser, country, language list, hour, weekday and visitor time zone, combinable with
   AND/OR. Competitors offer fixed geo/device dropdowns (paid at $18–300/mo); Shlink has only device/language/query-param.
2. **Landing pages built in**: 11 layouts (restaurant menu, visit card, event, form with relay, link hub) with a WYSIWYG editor. Bitly has
   simple pages, Rebrandly has link galleries, Linktree only link-in-bio. Only QR Code Generator PRO has comparable page types — and none has…
3. **Polyglot pages**: one page in several languages, auto-selected by browser language, RTL. **No competitor found has this.**
4. **Several QR codes per link with per-code scan attribution** (flyer vs poster vs table-tent) and QR-vs-link reporting. Unique.
5. **Brand / short-code protection** as a product, plus homograph/typosquat screening. Others screen for malware internally but don't sell protection.
6. **Teams from Free** (2 seats), multiple organizations per user, invitations, roles. Bitly gates users to Enterprise; Short.io to Team ($48).
7. **Generous analytics on low tiers**: referrers, UTM, device, country, compare, CSV/JSON/ZIP export from Starter (Bitly gates city/device
   to $199 Premium).
8. **Lightweight self-hosting**: one Go binary + Postgres, versus Dub's multi-service stack, Shlink's PHP + separate web client, Kutt's Node + Redis.
9. **i18n**: Hebrew/Russian with RTL — a real edge in the Israeli and Russian-speaking markets where the big players are English-only.
10. **Fine-grained plans**: entitlement tree with per-org / per-member overrides, ready for the custom plans in `BILLING.md`.

### Behind (table stakes we lack)
1. **Custom domains** — every competitor has them, most on the free or cheapest tier. This is the #1 reason people pay for a shortener.
2. **Payments** — we cannot take money yet.
3. **Password-protected links**, **A/B split**, **conversion tracking**, **webhooks**, **bulk CSV import**, **UTM builder**, **editable link
   preview (OG override)**, **app deep links with store fallback**, **unique visitors**, **city geo**, **folders/tags**.
4. **UTM passthrough** — we strip UTM/ref from the target; marketers expect them forwarded.
5. **Integrations**: Zapier/Make, Slack, Google Sheets, an MCP server (Dub has one), WordPress.
6. **SSO/SAML, audit log** — needed for Enterprise sales.
7. Scale story: stats written on the redirect path.

### Unique combination (positioning)
"Smart links + mini-sites + QR, in any language, self-hostable": a short link that can route by rule to a multilingual landing page with
per-placement QR codes and brand protection, on one Go binary. Nobody else covers routing + pages + polyglot + QR attribution + self-host.

---

## 4. Recommendations — what to build next (prioritised)

Effort: S = days, M = 1–3 weeks, L = a month or more.

| # | What | Why (gap / market need) | Effort |
|---|---|---|---|
| 1 | **Billing foundations + one real provider** (`BILLING.md` phases 2 and 5: money, annual price, subscriptions, fake provider, then Paddle/Lemon Squeezy or Stripe) | Can't earn without it; every competitor has checkout + trials | L |
| 2 | **Custom domains** (DNS CNAME verification, automatic TLS via Caddy on-demand / ACME, per-domain root redirect and 404 page, plan-gated count) | #1 paid feature everywhere; Short.io/Dub/Rebrandly give 1–5 free. Without it we don't compete in the paid segment | L |
| 3 | **UTM builder + UTM passthrough** (per-link templates, org defaults, forward `utm_*`/`ref` to the target) | Table stakes (Bitly Core, Dub, Rebrandly all have it); passthrough is already in the backlog | S–M |
| 4 | **Password-protected links + editable link preview (OG title/description/image override)** | Gated at $18–30 by Short.io, Dub, Rebrandly; we have the interstitial and preview pipeline already | S–M |
| 5 | **A/B / weighted split as a router branch type** (`random() < 0.3` in CEL, or a weights field), reported per branch | Dub sells it at $90; we already have the router and compare view, so this is cheap and makes the router story complete | S |
| 6 | **Conversion tracking + webhooks** (click/scan/form-submit/conversion events → HTTP webhooks; a small JS/pixel or server-side "lead/sale" API keyed by click id) | Dub Business, Rebrandly Professional and Short.io sell this; it turns analytics into ROI and completes the router→page→form funnel | M–L |
| 7 | **Move stats writes off the redirect path** (design exists) | Redirect latency is what competitors advertise (Dub edge redirects) | M |
| 8 | **Bulk create from CSV + folders/tags** | Bitly gates bulk to Growth, Dub/Short.io have folders; teams with hundreds of links need it | M |
| 9 | **App deep links** (iOS/Android app schemes / universal links with store fallback, built on the router) | Paid feature at Bitly Premium ($199), Rebrandly Growth, Short.io Team | M |
| 10 | **Unique visitors + city geo + public stats page + scheduled email reports** (all in the analytics backlog) | Dub/Rebrandly/Short.io show uniques; city is a Bitly Premium upsell; scheduled reports are a Rebrandly paid feature | M |
| 11 | **Setup wizard + private-server licence** (`docs/SETUP.md`) | Our self-host is lighter than Dub/Shlink/Kutt; a one-command install + licence keys makes it sellable | M |
| 12 | **Integrations**: Zapier/Make app, Slack, Google Sheets export, an **MCP server** over the API tokens | Dub ships an MCP server; AI agents creating links is a fresh market | M |
| 13 | **SSO (SAML/OIDC) + audit log** | Required by every Enterprise plan in the market; unlocks the "contact us" tier | M–L |
| 14 | **Hebrew/Cyrillic keys, server-rendered i18n (I8), ILS pricing** | Double down on the local-market edge no global player serves | S–M |
| 15 | **AI assist**: page copy translation for polyglot pages, suggested routing rules, auto-generated landing page from a URL | Translation directly amplifies a unique feature; AI is the 2026 marketing hook (Dub, Rebrandly, Short.io all advertise it) | M |

**Suggested order**: 1 and 2 in parallel (the two blockers to revenue), then the quick wins 3, 4, 5 (S each, close visible gaps
cheaply), then 7 (correctness/latency), then 6 and 8, then the rest by customer demand.

**Pricing changes** (feed into `BILLING.md`):
- Replace "Enterprise $99 unlimited" with **Business ~$79–99 (capped)** and **Enterprise = contact us / custom plan**.
- Raise Pro to ~$39–49 or reduce its seats; keep Starter at $9–12.
- Add monthly meters (links/month, tracked clicks/month) alongside totals.
- Offer annual at ~17–20% off, a 14-day trial, and gate custom domains by count (Free 0–1, Starter 1, Pro 5, Business 20+).

---

## 5. Sources

Official pages
- Bitly pricing: https://bitly.com/pages/pricing
- Dub pricing: https://dub.co/pricing
- Rebrandly pricing: https://www.rebrandly.com/pricing
- Short.io pricing: https://www.short.io/pricing
- QR Code Generator PRO pricing (limits only, prices not rendered): https://www.qr-code-generator.com/pricing/
- Linktree pricing (features only, prices not rendered): https://linktr.ee/s/pricing
- BL.INK pricing (redirects to Loftware): https://www.bl.ink/pricing → https://www.loftware.com/products/connected-packaging
- BL.INK plans help article: https://help.bl.ink/support/solutions/articles/36000248580
- TinyURL pricing (page did not render for the fetcher): https://tinyurl.com/app/pricing
- Shlink dynamic redirect rules: https://shlink.io/documentation/advanced/dynamic-rule-based-redirects-system
- Dub open source / self-hosting (AGPLv3 core + /ee): https://github.com/dubinc/dub

Third-party (used where official prices were not readable)
- Bitly monthly prices: https://www.redirhub.com/blog/bitly-pricing-2026 , https://www.activepieces.com/blog/bitly-pricing-2026-for-link-qr-code-and-domain-limits
- Dub price history: https://toolradar.com/tools/dub/pricing
- Rebrandly 2025 restructure: https://www.capterra.com/p/166180/Rebrandly/pricing/ , https://toolradar.com/tools/rebrandly/pricing
- Short.io annual discount: https://toolradar.com/tools/short-io/pricing , https://techyorker.com/products/short-io/
- TinyURL: https://t.ly/compare/tly/tinyurl , https://www.g2.com/products/tinyurl/pricing , https://linklyhq.com/review/tinyurl
- BL.INK: https://pricingsaas.com/companies/bl , https://propicked.com/marketing/bl-ink/pricing
- QR Code Generator PRO: https://ecommercefastlane.com/qr-code-generator-pro-vs-the-qr-code-generator/ , https://g2.com/products/qr-code-generator-pro/pricing
- Linktree: https://pricingsaas.com/companies/linktree , https://unil.ink/blog/linktree-pricing-2026
- Self-hosted comparison: https://selfhosting.sh/best/url-shorteners/ , https://ossalt.com/guides/best-open-source-alternatives-to-bitly-2026

lnk.by (this repo): `README.md`, `docs/ENTITLEMENTS.md`, `docs/ANALYTICS.md`, `docs/API_TOKENS.md`, `docs/BILLING.md`, `docs/AUTH.md`,
`docs/I18N.md`, `docs/SETUP.md`, `docs/STATS_COUNTERS.md`, `web/src/components/AppShell.tsx`, `shared/db/create.sql`,
`shared/service/routing/routing.go`, `shared/service/landingpage/layouts/`, `shared/service/urlrisk/`.

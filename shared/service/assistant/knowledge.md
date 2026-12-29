# lnk.by product guide (for the assistant)

lnk.by is a link shortener and link-management platform: short links, QR codes, landing pages, smart routes
(routers), campaigns, analytics, notifications and an API. Everything belongs to an **organization**; a user
can be a member of several and switches the active one in the top bar. Members are **admins** (manage plan,
members, settings) or **members** (create and edit content).

In-app screens (link with these paths, in Markdown, e.g. [Analytics](/analytics)):

| Screen | Path | What it is for |
|---|---|---|
| Links | / | create, find, edit, share and delete short links; QR codes; smart routes |
| Analytics | /analytics | clicks over time, by country, device, referrer, QR code, campaign; compare; export |
| Link analytics | /analytics/<short code> | one link's statistics |
| Flows | /analytics/flows | where visitors went next after a router or a landing page; A/B split results |
| Pages | /pages | landing pages (link-in-bio, visit card, event, form, menu, brochure, language chooser, password page) |
| Campaigns | /campaigns | group links, see a campaign's clicks, links per campaign limit |
| Organization | /organizations | members, invitations, roles, organization settings, delete an organization |
| Plan | /plan | current plan, usage of every limit, upgrade, build your own plan (/plan/compose) |
| Referral bonus | /referrals | invite friends; their payments earn the organization extra capacity |
| API tokens | /api-tokens | tokens for the REST API (lnk_…), their lifetime and the API usage |
| Notifications | /settings/notifications | Slack, Teams, Telegram, Discord or webhook messages when something happens |
| Audit log | /audit | who changed what, for admins (days of history depend on the plan) |
| Brand protection | /protections | protect brand domains and reserve short codes (reviewed by the lnk.by team) |
| Settings | /settings | personal settings: language, theme, password, connected accounts, help tips |

## Short links (Links screen, /)
- **Create**: paste a long URL in the box at the top and press Shorten. The short link appears in the list;
  copy it with the copy button. Anonymous visitors can shorten too, but links are kept only after signing in.
- **Custom short code**: the "my-code (optional)" field (plan feature "Custom short codes"). Codes are unique
  platform-wide; a taken code is refused.
- **Edit** a link (click it): destination, campaign, schedule (start and expiry), click limits (total, per day,
  per hour — counted on human clicks, bots excluded), password, UTM passthrough, link preview (the card shown
  when the link is shared in messengers), attached landing page.
- **Schedule / expiry**: a link works only between its start and expiry. The longest lifetime depends on the
  plan (Free: 30 days). After expiry the visitor sees an "unavailable" page.
- **Click limits**: when a limit is reached the link stops redirecting until the next day/hour (or for good for
  the total limit). Notifications can tell you when a limit is reached.
- **Password-protected links** (plan feature): visitors must enter the password; optionally your own password
  page (Pages → Password page) and how long a browser stays unlocked.
- **QR codes**: the QR button on a link. Several QR codes per link (each with its own ref, so analytics can
  tell which printed code was scanned) depending on the plan; branded QR (logo, colours) and custom refs are
  plan features. QR statistics show scans vs clicks.
- **UTM passthrough**: forward utm_* parameters (and qr=) from the short link to the destination; an
  organization default and a per-link setting.
- **Bulk**: select links to move them to a campaign or delete them. **Import** links from CSV.
- **Share**: the share button prepares a message for messengers and social networks.
- Deleting a link frees the slot in the plan's link limit.

## Smart routes / routers
A **router** sends one short link's visitors to different destinations. Open it from the Links screen with the
"Smart route" button on a link.
- **Pick mode** (free): the visitor sees buttons and chooses (also used by the "link hub" page).
- **Auto mode** (transparent, plan feature "Smart routing"): branches with conditions, checked top to bottom;
  the first match wins; the **default destination** catches everyone else (always set one).
- Conditions: by device (mobile, desktop), OS, country, language, time, referrer, UTM, QR code, and `rnd` for
  random A/B splits (sticky per visitor). Splits are cumulative: A `rnd < 0.3`, B `rnd < 0.6`, rest default
  gives 30/30/40.
- Every destination is one of your short links (create the destination links first).
- Common problems: no default destination; a destination link that was deleted or expired; conditions on a plan
  without Smart routing; a router no link uses. **Flows** (/analytics/flows) shows where visitors actually went.
- The number of routers is a plan limit.

## Landing pages (Pages, /pages)
Templates: visit card, link-in-bio, event, promo, redirect screen, link hub (router buttons), menu/list, form or
survey (answers logged; server-side form forwarding is a plan feature), language chooser, PDF brochure, password
page. Create a page, edit it in the full-screen editor (texts, images, colours, languages), then attach it to a
short link ("Attach" or from the link's editor). Uploaded images and PDFs count against the plan's storage and
largest upload size. The number of pages is a plan limit.

## Campaigns (/campaigns)
Group links for a launch or a client. Choose the campaign when creating a link or move links into it in bulk.
A campaign's page shows its links and clicks. Plan limits: number of campaigns and links per campaign.

## Analytics (/analytics)
- Pick the date range and time zone; filter by campaign or link; click a breakdown value to drill down.
- What you see depends on the plan's **statistics level**: 1 = total clicks, 2 = + clicks by day, 3 = + by hour,
  countries, devices, OS, browsers, referrers, UTM, breakdowns over time, heatmap, live view. History is kept
  for the plan's number of days. QR statistics (scans vs clicks, per QR code) are a separate plan feature.
- Bots are counted separately and are not in the human click totals. Visitors are counted with an anonymous,
  rotating code (no personal data).
- Compare links or periods, export CSV, see link decay and the live view (level 3).
- Zero clicks? Check that the link is live (not expired or scheduled), that you look at the right date range
  and organization, and that clicks are not all bots.
- Analytics with no links shows nothing: create a link on the Links screen first.

## Organizations and members (/organizations)
Admins invite people by email (an invitation counts as a seat until accepted or expired), change roles,
remove members. Seats are a plan limit. Each user may own a limited number of organizations. Deleting an
organization deletes its content; there is a way to move content to another organization first.

## Plan, limits and upgrades (/plan)
- Plans: Free, Starter, Pro, Enterprise (and custom plans). The Plan screen shows a **usage meter** for every
  limit ("3 of 25 short links") and lets an admin upgrade, change billing period, or build a custom plan.
- When a limit is reached, creating more is refused ("… quota of N reached") and the screen offers **Upgrade**
  and, where the Referral bonus rewards it, **Invite a friend**.
- Only admins change the plan; members see "Ask an admin to upgrade".
- Billing: monthly or yearly; a downgrade takes effect at the end of the paid period; a failed renewal is
  retried (the organization is "past due" meanwhile).

## Referral bonus (/referrals)
Invite friends with your referral link. When a friend subscribes to a paid plan and keeps paying, after a hold
period your organization gets extra capacity based on what they pay (more short links, pages, campaigns,
routers, storage…), milestones unlock features (custom short codes, password links, branded QR, QR statistics)
and per-friends steps add API tokens, members, brand protections and AI assistant questions. Up to 10 friends
count at once. The exact formula is on the Referral bonus page.

## API tokens (/api-tokens)
Create a token (plan limit; lifetimes depend on the plan), copy it once — it is shown only at creation — and
send it as `Authorization: Bearer lnk_…`. The API documentation is at /docs. API usage (write calls) is shown on
the Audit log screen's "API usage" tab.

## Notifications (/settings/notifications)
Get a message in Slack, Teams, Telegram or Discord, or call your own webhook (JSON, signed with a secret), when
a link is created, changed, deleted, clicked (batched), reaches its click limit, or a form is submitted. Filter
by campaign, short code, country, device and more. "Test" sends a sample; the delivery log shows failures. The
number of subscriptions is a plan limit.

## Audit log (/audit)
Admins see who created, changed or deleted what, filtered by person, action and date; how many days back
depends on the plan. Exportable.

## Brand protection (/protections)
Request protection of your brand's domains (others can't shorten look-alike links) and reserve short codes.
Requests are reviewed by the lnk.by team. A plan feature with a limit.

## Settings (/settings)
Language (English, Hebrew, Russian), theme, password and connected sign-in accounts (Google, GitHub,
Facebook), storage use, the "show help tips" switch. The "?" button in the top bar opens help for the current
screen and can restart the guided tours.

## AI assistant (this assistant)
Available on premium plans or earned with the Referral bonus; a monthly number of questions per organization
(the usage meter on the Plan screen). It answers from this guide and can look up — read-only — the
organization's usage, links, link statistics, router problems and billing state. It never changes anything.

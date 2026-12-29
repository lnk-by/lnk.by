# Link preview (social card)

The card that messengers and social apps (WhatsApp, Telegram, Slack, Facebook, X, LinkedIn…) show for a
shared short link. Code: `shared/service/preview/`.

## Automatic (captured) preview

- **When:** on link create, on target change, on 🔄 refresh (`POST /shorturls/{id}/preview`), when an
  attached landing page is saved, and periodically by the [automatic refresh](#automatic-refresh).
  Stored in `link_preview` (one row per link).
- **Plain link:** fetch the target as a crawler (SSRF-safe), parse Open Graph title / description /
  image / favicon. A real `og:image` is re-hosted and resized to a messenger-safe JPEG (≤1200px, <300 KB)
  at `/landingpages/images/previews/<key>.jpg`. No `og:image` (or the fetch fails) → we render a
  1200×630 card (`card.go`) from the title, description and favicon or a domain monogram. The favicon is
  the largest declared icon (`sizes`; an unsized `apple-touch-icon` counts as 180px; SVG and `mask-icon`
  skipped), else `/favicon.ico`.
- **Landing-page link:** a themed card built from the page's content and colours (`landingcard.go`).
- `link_preview.generated` records whether the image is our rendered card (true) or a re-hosted
  `og:image` (false); NULL = captured before migration 0040, treated as generated.

## Custom (editable) preview

The link's creator or an org admin can override the **title**, **description** and **image**
(migration `0040_link_preview_override.sql`, table `link_preview_override`).

- Each field independently: `''` = use the captured value. The effective card is
  `override || captured`, per field (`preview.Apply`).
- Overrides live in their own table, so every automatic re-capture rewrites only `link_preview`;
  the overrides keep winning.
- **Custom image:** uploaded (JPEG/PNG/GIF/WebP, within the plan's per-file limit; it counts against the organization's storage, docs/UPLOADS.md), resized by the same pipeline as a captured
  `og:image`, stored at `/landingpages/images/previews/<key>-custom.jpg` (apart from the captured one).
- **Custom text on a generated card:** when the automatic image is our rendered card and there is no
  custom image, the card is drawn with the custom title/description. A text change (or reset) redraws
  the card synchronously and **locally** (`preview.Redraw`): from the captured title/description already
  in `link_preview` and the favicon kept in `link_preview.card_icon` — no fetch of the site, so it works
  when the site is down and never silently picks up changes there (that's the 🔄 refresh's job). The
  captured title/description stay automatic. A re-hosted `og:image` carries no text and is left alone.
  A landing-page link's card is re-rendered from the page (also local). Only a link with no redrawable
  capture (none, or `generated` NULL from before 0040) falls back to a re-capture.
- **Reset:** per field (`PUT` with that field `''`) or all (`DELETE`), which also deletes the custom
  image file.
- **Delete:** deleting the link cascades both rows and removes both image files. The lazy cleanup of an
  expired link (`CleanupExpired`) drops only the captured preview and keeps the owner's overrides.

### API

| Method | Path | Who | |
|---|---|---|---|
| GET | `/shorturls/{id}/preview` | org member | `{automatic, custom, effective, generated}` |
| PUT | `/shorturls/{id}/preview` | creator / org admin | `{title, description, image}`; `image` may only be `''` (remove) or the current custom path (keep) |
| DELETE | `/shorturls/{id}/preview` | creator / org admin | reset all to automatic |
| POST | `/shorturls/{id}/preview/image` | creator / org admin | multipart `file` |
| POST | `/shorturls/{id}/preview` | org member | re-capture the automatic preview; returns the effective one |
| GET | `/link-previews?keys=a,b` | org member | effective previews for the Links list |
| GET | `/organizations/{id}/preview-settings` | org member | `{refreshDays, platformDefaultDays, planMinDays, effectiveDays}` |
| PUT | `/organizations/{id}/preview-settings` | org admin / superadmin | `{"refreshDays": null\|0\|N}` |

`PUT /shorturls/{id}/preview` also takes an optional `autoRefresh` (`false` = keep this preview); a body
with only `autoRefresh` leaves the custom values alone. The `GET`/`PUT`/`DELETE` state carries
`autoRefresh`, `checkedAt` (last successful fetch), `nextRefreshAt`, `refreshable` (a plain http(s) link)
and `refreshDays` (the organization's effective interval, 0 = off).

## Automatic refresh

Sites change their title, description and `og:image`; the automatic preview follows them by itself. Only
the captured preview (`link_preview`) is re-fetched — the owner's overrides live in their own table and
always win field by field, so a partly overridden link is refreshed too. Code:
`shared/service/preview/refresh.go`, `policy.go`.

### Policy (three levels)

1. **Platform:** `PREVIEW_REFRESH_DEFAULT_DAYS` (default 7; `0` = off unless an organization opts in).
2. **Organization:** `organization.preview_refresh_days` — NULL = platform default, `0` = off, else days
   (1..365). Settings → *Link previews* (org admins). Choosing a shorter interval pulls in links already
   scheduled further out.
3. **Plan:** entitlement `preview_refresh_min_days`, the fastest allowed rate — Free 30, Starter 7,
   Pro 1, Enterprise 1 (composable feature, `KindDays`: lower = more). A faster organization choice is
   refused (400 "Your plan allows automatic preview refresh at most every N days").

Effective interval = max(organization or platform days, plan minimum); off at the organization (or the
platform with no organization choice) wins. **Per link:** "Keep this preview (don't refresh
automatically)" = `link_preview.auto_refresh = false` (creator / org admin, like editing the preview);
captures never reset it.

### Adaptive scheduling

Columns on `link_preview`: `next_refresh_at`, `unchanged_runs`, `failed_runs`, `source_image` (the
target's own `og:image` URL behind our re-hosted copy), `checked_at`.

- **Unchanged** (same title, description and `og:image` URL): `unchanged_runs + 1`, next in
  base × 2^min(unchanged_runs, 2) (at most 4× base). The stored image isn't touched or re-downloaded.
- **Changed:** re-captured; the `og:image` is re-hosted only if its URL changed (a text-only change keeps
  the re-hosted copy; a generated card is redrawn). `unchanged_runs = 0`, next in base.
- **Failed** — fetch error, HTTP error, or a page with no title and no image (consent / bot walls):
  **the old preview is kept as it is** (never make a preview worse), `failed_runs + 1`, next in
  base × 2^failed_runs, at most 90 days. A success resets `failed_runs`.
- **New captures** (create, target change, 🔄) schedule base ahead and reset both counters.

### Selection (one query per run, most overdue first)

A link is refreshed when it is active now (status and validity window, as the redirect), points to an
http(s) target (not a landing page — its card is rendered from the page — nor a router), `auto_refresh`
is on, its policy isn't off, it's due (`next_refresh_at <= now`, NULL = captured before scheduling),
it was clicked in the last 30 days (`daily_count`), and not all of title, description and image are
overridden (nothing automatic would show). Politeness: fetches are sequential, at most 3 links of one
host per run — the rest stay due for the next run, their schedule untouched. One run at a time across
instances (a Postgres advisory lock). The run also deletes the captured previews (row + image) of links
expired more than 30 days ago (the overrides stay) — the sweep behind the lazy `CleanupExpired`.

### Running it

- **Standalone server:** `preview.RunRefreshLoop`, started in `server/main.go`.
  `PREVIEW_REFRESH_INTERVAL` — a Go duration, default `1h`; `0`/`off` disables it.
  `PREVIEW_REFRESH_BATCH` — links fetched per run, default 50.
- **AWS:** lambda `aws/preview/refresh` runs one `RefreshDue` pass per invocation
  (`PREVIEW_REFRESH_BATCH`, default 50; stops early at the invocation deadline). Deployed via
  *Manage Application* (`deploy_preview_refresh`) / `deploy-one-lambda.yml`, which creates it without an
  API route (256 MB, 900 s) and an hourly EventBridge rule `aws_preview_refresh_schedule`
  (`rate(1 hour)`). Like the API lambda it needs outbound internet access to fetch the sites.

**Caveat:** messengers cache cards on their side (WhatsApp, Facebook, LinkedIn, Telegram, Slack… for days
or until a manual re-scrape, e.g. Facebook's Sharing Debugger or Telegram's @WebpageBot). A refreshed
preview reaches a chat only when the messenger fetches the link again.

## Serving to crawlers

On redirect, a known preview crawler (`IsCrawler`) gets a tiny HTML page with the **effective** OG /
Twitter tags (`preview.Load` → `preview.HTML`) instead of a 302; humans get the redirect. The standalone
server (`shared/httpapi` `/go/:id`) and the AWS redirect lambda (`aws/redirect`) both call `preview.Load`,
so both serve the custom values. Images are root-relative paths made absolute with the request host.

## Web

The link editor (Links → edit) has a **Link preview** section: the card as it will look (image, title,
description, short domain), editable title/description, image upload / replace / back to automatic, and
reset per field or all. Below the card: "Captured <when> · next automatic refresh <when>" (or why it's
off — this link or the organization) and the "Keep this preview" checkbox. The Links list thumbnail shows
the effective preview. Settings → *Link previews* sets the organization's refresh interval.

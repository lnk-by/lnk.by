# Analytics v2: referrers, platform-wide stats, comparison, QR refs, history limits

Branch: `feature/analytics-referrers-compare` (from `main` @ d0ed99e). Status: **implemented** (phases below); not yet
merged. The checklist at the end tracks what is done, so the work can be resumed from this file alone.

> **Storage superseded (migration 0045).** Clicks are now stored as one raw row each in `click_event`, and every
> statistic is a query on it: see [CLICK_EVENTS.md](CLICK_EVENTS.md). The counter and breakdown tables described
> below (`total_count`, `daily_count`, `hourly_count`, `bot_hourly_count`, `click_dim_*`, `useragent_count`,
> `country_count`) and the purge are gone. The API, the goals and the UI described here still apply, except that
> breakdowns are now in the viewer's time zone and `dimsSince` / `dimsHourlySince` were removed.

## Goals (from the product owner)

1. Click stats by **referrer host**.
2. **Superadmin** sees stats per organization *and* for the whole platform.
3. Every chart can **compare**: several time periods, and several links/campaigns side by side.

Agreed extras (inspired by bit.ly, Dub, Short.io, Rebrandly):

4. **QR scans vs clicks**, with **several QR codes per short link, each with its own ref** (e.g. "flyer",
   "poster"), so you can tell which printed code was scanned. Plan limit: **max QR codes per link**.
5. **`?ref=` and UTM breakdown** (`utm_source`, `utm_medium`, `utm_campaign` on the short link).
6. **Bots out of totals** (still shown separately).
7. Days and hours in the **viewer's timezone** (now all UTC).
8. **History limit per plan**: how far back stats are kept and shown.

Decisions taken: one general per-day breakdown table (not one table per dimension, not a raw click log); our own
SVG charts (no chart library).

## Facts about the current system (before this branch)

- Counters (see `docs/STATS_COUNTERS.md`): `total_count(key)`, `daily_count(key, yr, mon, d01..d31)`,
  `hourly_count(key, bucket_date, hour00..23)`; all UTC. `useragent_count` and `country_count` are **lifetime**
  wide rows per key (no dates), so the UI's date pickers don't apply to them.
- `stats.Event` already carries `Referer`, `Language`, `UserAgent`, `Country`, but **referrer is never stored**.
  Both transports build the event: `shared/httpapi/httpapi.go` `sendStatistics` (synchronous) and
  `aws/redirect/main.go` (async invoke of the `aws_stats_record` lambda).
- Writes: `stats.Process` -> `db.BulkUpdateWithID`: one pgx batch, one round trip, atomic; each receiver returns
  SQL with `$1` = key.
- Limits (`shorturl.RetrieveValidSQL`) read `total_count`/`daily_count`/`hourly_count`. **Bots must keep counting
  toward limits**: the bot flag is a self-declared user agent, so excluding bots from limits would let anyone
  bypass a limit. *(Superseded 2026-12: limits now count human clicks only, so they match what Analytics
  shows; see docs/CLICK_EVENTS.md "Click limits and bots" for the decision and the bypass trade-off.)*
- Reads: only `GET /shorturls/:id/stats` (one key, full history, no range). The Analytics and Campaign pages call it
  **once per link** and sum in the browser. For a superadmin `OrgScope()` is nil, so the Analytics page silently
  fans out over **every link on the platform**, ignoring the selected org.
- QR: one design per link in `shorturl_qr(key, config)`; the QR encodes the plain short URL.
- Charts: hand-made CSS bars in `web/src/components/charts.tsx`; `StatsView.tsx` keeps a local range per chart.

## Design

### Storage

Migration `0032_analytics_v2.sql`.

**`click_dim_daily`**: one narrow row per link, UTC day, dimension and value.

```sql
CREATE TABLE click_dim_daily (
    key    VARCHAR(32) NOT NULL,
    day    DATE        NOT NULL,
    dim    VARCHAR(16) NOT NULL,
    value  VARCHAR(128) NOT NULL,
    clicks INT NOT NULL DEFAULT 0,
    PRIMARY KEY (key, day, dim, value)
);
CREATE INDEX click_dim_daily_day ON click_dim_daily (day);   -- platform-wide reads + retention purge
```

Dimensions (`dim`), written for **human** clicks only:

| dim | value |
|---|---|
| `referrer` | normalized host, or `(direct)` when there is no referrer |
| `country` | ISO alpha-2 or `UNKNOWN` |
| `device` | desktop / tablet / mobile / other |
| `os` | windows / linux / macos / ios / android / other |
| `browser` | chrome / opera / ie / edge / firefox / safari / other |
| `source` | `qr` or `link` |
| `qr` | the QR code's ref (only for a ref registered on that link) |
| `ref` | `?ref=` (or `?via=`) on the short link |
| `utm_source`, `utm_medium`, `utm_campaign` | from the short link's query |

Why narrow rows: referrer/ref/UTM values are unbounded, so they cannot be columns. Cost: about 6-10 small upserts
per human click, in the same single batch round trip.

**Cardinality cap (abuse guard).** Referrer, ref and UTM are attacker-controlled. A new value is inserted only while
the link has fewer than **200 distinct values for that dim on that day**; beyond that it is counted as `(other)`.
The check runs only on the insert branch (first click of a value), so the normal update path is unchanged. Values
are lowercased, trimmed, restricted to a safe charset and cut to 64 chars.

**Referrer normalization.** Host only (scheme, path, query dropped); lowercase; strip `www.` and `m.`; aliases
merged: `l.facebook.com`/`lm.facebook.com` -> `facebook.com`, `t.co` -> `x.com`, `twitter.com` -> `x.com`,
`lnkd.in` -> `linkedin.com`, `google.<cc>`/`google.co.<cc>` -> `google.com`, `out.reddit.com` -> `reddit.com`.
A referrer equal to our own host is `(direct)`.

**Bots.** New `bot_hourly_count(key, bucket_date, hour00..hour23)`, same shape as `hourly_count`, written only for
bot clicks (rare, so few rows). `daily_count`/`hourly_count`/`total_count` keep counting everything (limits).
Human series = hourly - bot_hourly; human day = sum of human hours. The `device=bot` column of the lifetime table
stays as is.

**Lifetime tables.** `useragent_count`/`country_count` keep being written (cheap, and they are the only source for
clicks before this migration). Range-based breakdowns come from `click_dim_daily`, so they start at migration day;
the UI says so for ranges that begin earlier. They can be dropped once history in the new table is long enough.

**Hourly QR and tag breakdowns (migration 0035).** `click_dim_hourly (key, at, dim, value, clicks)`: the `source`,
`qr` and campaign tag (`ref`, `utm_source`, `utm_medium`, `utm_campaign`) breakdowns again (`stats.HourlyDims`), per UTC hour (`at` = start of the hour), written in the same statement as `click_dim_daily`
(one more data-modifying CTE, no extra round trip). It lets QR scans and tags be shown as lines over time, by hour of day,
on hourly charts and in the viewer's time zone. A tag value new for the day past the per-day cap (200) is stored as
`(other)` in both tables, so visitor-made tags cannot grow the hourly table without bound. It starts at migration day: the summary builds the per-day QR/link series from it from its
first full UTC day on and from `click_dim_daily` (UTC days) before; hour series exist only from it. Purged with the
other per-day tables.

**QR codes.** New `qr_code` table; the old `shorturl_qr` row becomes the link's first QR code (ref `qr`).

```sql
CREATE TABLE qr_code (
    id         UUID PRIMARY KEY,
    key        VARCHAR(32) NOT NULL REFERENCES shorturl(key) ON DELETE CASCADE,
    ref        VARCHAR(32) NOT NULL,          -- [a-z0-9-], unique per link; encoded as <short>?qr=<ref>
    name       VARCHAR(128) NOT NULL DEFAULT '',
    config     JSONB NOT NULL DEFAULT '{}',   -- design, as shorturl_qr.config
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (key, ref)
);
```

A scan of `<short>?qr=<ref>` records `source=qr` and `qr=<ref>` (unknown refs: `source=qr`, `qr=(unknown)`).
Printed codes made before this change encode the plain URL and stay counted as `link`.

**Entitlements** (new columns, NULL = inherit; numbers are placeholders to be reviewed with pricing):

| capability | root / Free | anon | Starter | Pro | Enterprise |
|---|---|---|---|---|---|
| `max_qr_codes_per_link` | 1 | 1 | 5 | 25 | -1 (unlimited) |
| `stats_history_days` | 30 | 0 | 365 | 730 | -1 (unlimited) |

### Redirect

Both transports add to the event: `QR` (from `?qr=`), `Ref` (`?ref=` or `?via=`), `UTMSource`, `UTMMedium`,
`UTMCampaign`. These query params are consumed by the shortener, not forwarded (the target is unchanged, as today).
The receivers classify bot vs human with `stats.IsBot` (the user-agent parser, link-preview fetchers, scripts and
the empty agent; see docs/CLICK_EVENTS.md "How bots are detected").

### Read API

`GET /stats/summary` replaces the per-link fan-out.

- Scope: active org from `X-Org-Id` (members); `?platform=1` for **all organizations** (superadmin only); a
  superadmin with an `X-Org-Id` gets **that** org only (fixes the implicit cross-org fan-out). Narrowing:
  `?campaign=<id|none>`, `?keys=a,b,c`.
- Range: `?from=YYYY-MM-DD&to=YYYY-MM-DD` (inclusive, the viewer's local dates) and `?tz=<IANA name>` (default UTC).
- History limit: `from` is clamped to `today - stats_history_days` (per the owning org's plan; superadmin unlimited);
  the response says `historyFrom` so the UI can explain it.
- Plan depth: the existing `stats_level` gate applies (0 none, 1 total, 2 +daily, 3 +hourly/geo/breakdowns).
- Response:

```json
{
  "from": "2026-11-18", "to": "2026-12-18", "tz": "Asia/Jerusalem", "historyFrom": "2026-11-18",
  "total": 1234, "humans": 1200, "bots": 34,
  "byDay":  {"2026-12-01": 40},            // humans, in tz
  "byHour": {"00": 3, "...": 0},           // hour of day in tz, humans
  "byHourDate": {"2026-12-01": [0, 1, "..."]},
  "dims": {"referrer": {"x.com": 40}, "country": {}, "device": {}, "os": {}, "browser": {},
           "source": {"qr": 10, "link": 1190}, "qr": {"flyer": 7}, "ref": {}, "utm_source": {}},
  "dimsByDay": {"source": {"qr": {"2026-12-01": 3}, "link": {"2026-12-01": 37}},   // source, qr and tags; local dates
                "qr": {"flyer": {"2026-12-01": 3}}},
  "dimsByHourDate": {"source": {"qr": {"2026-12-01": [0, 1, "..."]}}, "qr": {}},    // local date -> 24 hours
  "dimsByHour": {"source": {"qr": {"18": 2}}, "qr": {"flyer": {"18": 2}}},          // local hour of day
  "links": [{"key": "abc", "clicks": 600}], "campaigns": [{"id": "...", "clicks": 900}]
}
```

Timezone: every series, breakdowns included, is grouped in `tz` from the raw clicks (since migration 0045), so all
of them are exact.

Comparison needs no extra endpoint: the UI requests the summary once per series (current + previous period, or up
to 5 links/campaigns).

Drill-down filters (`filter=dim:value`), one breakdown over time (`series=<dim>`), `GET /stats/live` and
`GET /stats/decay`: see "More analytics" below.

`GET /shorturls/:id/stats` stays (CSV export, compatibility). Like the rest of Analytics it counts humans only,
in `total` and in every series and breakdown; bots are apart in `bots` (lifetime) and in the `device_bot`
bucket of `byAgent` (see docs/CLICK_EVENTS.md "Click limits and bots").

`GET /stats/flows/{router|page}/{id}` (same org/platform scope, range, zone, history clamp and level gating; no
campaign/keys narrowing) reports where the visits of a router or a landing page went: see [FLOWS.md](FLOWS.md).

`GET /stats/totals` (same scope and narrowing, no range) returns `{"totals": {key: clicks}}`: every link's
lifetime human clicks as `/shorturls/:id/stats` reports `total` (dropped months in `archived_clicks -
archived_bot_clicks` plus the kept `NOT bot` clicks; bots excluded, as everywhere in Analytics), links without
clicks as 0. The Links list uses it instead of one stats call per link.
A plan below statsLevel 1 gets an empty map.
The same call (one query, `stats.Counts`) also returns `today` and `hour`: every link's human clicks since the
start of the current UTC day / hour, the windows of the daily / hourly click limits. They follow the plan like
the series: `today` only from statsLevel 2, `hour` only from statsLevel 3 (a superadmin gets both); below that
the key is absent. `limits` (each set click limit with its use) comes on every plan, so a limited period's use
shows even when the plan has no such statistic. The Links list's Clicks column switches between Total, Today
and This hour with them (docs/CLICK_EVENTS.md "Usage in the UI").

QR endpoints: `GET /shorturls/:id/qrcodes`, `POST` (create, enforces `max_qr_codes_per_link` and the existing
branded-QR gate), `PUT /shorturls/:id/qrcodes/:ref` (rename/design), `DELETE`. The old single-QR endpoints keep
working against the link's first QR code.

### History retention (purge)

`stats.Purge(ctx)`: for each org, delete `click_dim_daily` and `hourly_count`/`bot_hourly_count` rows older than the
org's `stats_history_days` + 30 days grace, and `daily_count` month rows that end before that cutoff. Unlimited plans
are skipped. Runs daily from a goroutine in `server`; on AWS a scheduled lambda is backlog. A plan upgrade shows
older history only if it has not been purged yet (the grace period covers prompt upgrades).

### Web UI

- **SVG charts** (`web/src/components/svgcharts.tsx`): time-series line/area and grouped bars with an optional
  comparison series (drawn faint), multi-series with a legend, hover tooltip, accessible labels.
- **Analytics page**: one range picker for the whole page (presets 7d/30d/90d/12m + custom); **Compare to**:
  none / previous period / same period last year / custom; tiles with deltas ("+18% vs previous 30 days");
  clicks-over-time and hour of day share checkboxes that add lines for link clicks, QR scans and, for one link,
  each QR code (up to 5 lines; from `dimsByDay` / `dimsByHourDate` / `dimsByHour`, with a note when the range starts
  before the hourly breakdowns); breakdown panels (Referrers, Sources incl. QR by ref, Ref/UTM, Countries with the
  map, Devices/OS/Browsers), all range-aware; top links / campaigns. **Compare items**: pick 2-5 links or campaigns
  to see them as separate series.
- Superadmin: scope selector **All organizations** / a specific org.
- Timezone: browser zone by default, toggle to UTC.
- Bots: totals exclude them; a small "bots filtered: N" note.
- Link detail and campaign pages use the same summary-based view.
- **QR panel**: list the link's QR codes (name, ref, scans), add one within the plan limit, edit design, download
  (encodes `?qr=<ref>`), delete.

## Phases and progress

- [x] P0 Design doc (this file)
- [x] P1 Migration 0032 (click_dim_daily, bot_hourly_count, qr_code + copy from shorturl_qr, entitlement columns
      + seeds), create.sql/drop.sql updated
- [x] P2 Write path: event fields, referrer normalization, dim receivers with cardinality cap, bot hourly, both
      transports; tests
- [x] P3 Entitlements: `MaxQRCodesPerLink`, `StatsHistoryDays` through entitlement.go/bundle.go/plan.go/httpapi
      checks + web types
- [x] P4 Read path: `GET /stats/summary` (scope, range, tz, history clamp, stats_level gate); tests
- [x] P5 QR codes API (CRUD + limit); tests
- [x] P6 Retention purge + server ticker; tests
- [x] P7 Web: SVG charts with comparison/multi-series
- [x] P8 Web: Analytics page rework (range, compare, tiles, breakdowns, superadmin scope, tz), link + campaign pages
- [x] P9 Web: QR panel with several QR codes per link
- [x] P10 OpenAPI + docs (ENTITLEMENTS.md, STATS_COUNTERS.md), `make ci`, manual check in the browser

## Export (`GET /stats/export`)

The scope, range and time zone of `/stats/summary`, as granular rows instead of totals:

| Table | Rows | Plan statsLevel |
|---|---|---|
| `links` | each link: key, target, campaign, status, created_at, clicks, bots (+ qr_scans at level 3), visitors, returning | 1 |
| `daily` | local date × link: clicks, bots, visitors, returning | 2 |
| `hourly` | local hour × link: clicks, bots, qr_scans, visitors, returning | 3 |
| `breakdowns` | local date × link × dimension × value: clicks, visitors | 3 |

`visitors` and `returning` are counted per row as in the summary (docs/CLICK_EVENTS.md, "Visitors"), so rows
don't add up: a person who clicked two links, or on two days, is in both rows.

`format=csv&table=…` (UTF-8 with a BOM, so Excel shows Hebrew/Russian), `format=json` (every allowed table, or
`table=…`), `format=zip` (a CSV per allowed table). Rows are streamed; `statsHistoryDays` clamps `from` as in the
summary. The dashboard's Export menu offers each, for the period and scope on screen; it replaces the link page's
old all-time CSV and summary-JSON buttons (the per-link `GET /shorturls/:id/stats?format=csv` endpoint remains).

## More analytics (branch `feature/analytics-more`, December 2026)

Four additions the raw click log (docs/CLICK_EVENTS.md) made possible. All of them go through the one query layer
(`shared/service/stats/query.go`, `clicksCTE`), so a future rollup can still slot in behind it. No rollup, cache
or new index: raw queries on the `(org_id, ts)` / `(key, ts)` indexes are fine below ~10M kept rows (product
decision). No migration. Bots are excluded everywhere (counted apart in `bots` where shown).

### 1. Drill-down filters

- **API**: `filter=dim:value`, repeatable, on `/stats/summary`, `/stats/export`, `/stats/live` and `/stats/decay`.
  Dimensions are ANDed, values of one dimension ORed (`filter=country:DE&filter=country:FR&filter=device:mobile`).
  Dimensions: referrer, country, device, os, browser, source (`link`|`qr`), qr, ref, utm_source, utm_medium,
  utm_campaign. The value is everything after the first colon. At most 20 filters, values up to 100 characters.
- **Safety**: the dimension must be a key of `dimExprs` (`stats/filter.go`): an unknown one is a 400. Each filtered
  dimension adds a fixed, whitelisted condition `('<dim>:' || COALESCE(<expr>, '')) = ANY($8::text[])`; every value
  travels in that one bind parameter (`clickArgs` always passes `$8`, NULL without filters). No SQL is built from
  request text; tests send SQL-looking dimensions (400) and values (matched as data, 0 clicks).
- **Gating**: filters need statsLevel 3 (403 below), as the breakdowns they come from.
- **Visitors**: the visitor counts of a filtered view count the filtered clicks; "returning" still looks for an
  earlier sighting anywhere in the scope (a visitor who first came from x.com and now from Google is returning).
- **UI**: in every breakdown panel (referrers, sources and tags, countries, devices/OS/browsers) a value is a
  button: clicking it narrows the whole dashboard (tiles, both time charts, the other breakdowns, the map, top
  links/campaigns on the Analytics page, the comparison series, compare items, live, decay, and the Export menu).
  Active filters are chips above the charts ("Showing only Country: Germany or France and Device: Mobile"), each
  removable, plus "Clear filters". They are kept in the page URL as `?f=dim:value` (repeated), so a filtered view
  can be shared or reloaded; a plan below level 3 ignores them. Same on the single-link and campaign pages (they
  share `StatsDashboard`). Helpers: `web/src/lib/statsFilters.ts` (tested).

### 2. Any breakdown over time

- **API**: `/stats/summary?series=<dim>&seriesTop=5` (1..10, default 5) adds `series`: `{dim, values, totals,
  byDay, byHourDate?}`, the top values per local date in the viewer's zone, the rest summed into `(other)`
  (listed last). `byHourDate` (value → date → [24]) only for ranges shorter than 7 days, to keep the response
  small. Only the requested dimension is returned. statsLevel 3 (omitted below); unknown dimension → 400.
- **UI**: "Breakdown over time" card with a dimension picker: the top 5 as lines (series colours 1–5) and "Other"
  as a dashed grey line; per hour on 1–2 day ranges, per day, or per week, like "Clicks over time". Legend, hover
  tooltip, table view. It is fetched by its own request (`top=1`), so switching the dimension doesn't reload the
  page; it respects the filters and zone.

### 3. Weekday × hour heatmap

- No new endpoint: computed in the browser from the summary's `byHourDate` (local date → 24 hours, already in the
  viewer's zone and already filtered), so it is exact and costs nothing. statsLevel 3 (as `byHourDate`).
- 7×24 grid, single-hue sequential scale (series-1 mixed into the surface in 5 steps on a square-root scale; empty
  hours in the track grey), legend "fewer … more", a readout of the hovered cell under the grid, a title per
  cell, and a table view (hours × weekdays). The week starts as in the viewer's locale (`Intl.Locale` week info,
  with a region table fallback: Hebrew/US Sunday, Russian/UK Monday). Hours run left to right in every
  language, like the other time axes; day names are localized. Helpers: `web/src/lib/heatmap.ts` (tested).

### 4. Live view and link decay

- **`GET /stats/live`** (scope + filters, no range): `{from, minutes[60], total, bots}`: the last 60 minutes
  per minute, the last entry being the current minute. The range is the last hour only (`ts >= now-59min`), so
  Postgres prunes to the current partition (and the previous one in a month's first hour). `Cache-Control:
  no-store`. The dashboard polls every 20 s while the tab is visible, pauses on `visibilitychange` and refreshes
  at once when shown again: a "Last hour" tile (with a paused state) and a "Live" per-minute bar chart in the
  viewer's zone.
- **`GET /stats/decay`** (scope, range, zone, filters; `maxAge` 1..365, default 90): human clicks in the range
  (history-clamped) by whole days (24 h) between `shorturl.created_at` and the click, summed over the scope's
  links: `{from, to, tz, historyFrom?, maxAge, byAge[maxAge+1], older, total, links}`. A click logged before its
  link's `created_at` counts as age 0. For one link (`keys=<key>`, the link page) it is that link's own curve.
  - `since=created` (the card's default, "Since creation"): the range becomes the last 365 days (then the
    history clamp) and only links **created** inside it count, so each is followed from its day 0 — no link's
    launch days are cut off by the page's period. `young` (links younger than `maxAge` days, which have no tail
    yet) is reported; the card warns that they make the curve fall faster. "Selected period" keeps the old
    meaning (the period's clicks at whatever age their link had).
- **Half-life** (UI, `web/src/lib/decay.ts`, tested): the smallest age by which half of the window's clicks
  (ages 0..maxAge, `older` excluded) had happened, shown as "half of these clicks came within N days of the
  link's creation". The card toggles per-day clicks / cumulative %.
- **Gating**: the live view needs statsLevel 3 (per-minute detail, finer than level 3's hours, and a reason to
  upgrade during a launch); decay needs 2 (a day-resolution series). Filters on either need 3. Superadmin and the
  platform view are unlimited.
- **Map**: countries with clicks are clickable (toggle the country filter, like the list); highlighted countries
  (filtered ones, and the countries of filtered cities) keep their click colour and get a thick outline in the
  ink colour, the rest fade (see "Cities", "Map"). The list stays the keyboard way to pick.
- **"Other"** (`(other)`: the long tail past a breakdown's top values, and referrers without a readable host) is
  shown but not clickable: as a filter it would match only the latter.

### Open items

- Since-creation decay still counts young links in their early days only (reported as `young`); a per-age
  average over links old enough to reach that age would remove the bias, if it ever matters.
- Breakdown over time: lines or stacked areas ("Chart style", remembered per device in localStorage); stacked
  puts "(other)" at the bottom and the tooltip adds the total.
- Not opened in a browser on this branch (type-checked, unit-tested, built): the layout of the new cards, the
  heatmap in Hebrew and dark mode want a visual check.

## Cities (branch `feature/city-geo`, December 2026)

City-level click geography as a paid breakdown. Everything is resolved from a **local database file**: no
external service is called per click.

### Where a city comes from

`stats.ResolveLocation` picks the visitor's place, best source first (the chain the country already used):

1. **Edge headers**: a trusted CDN's resolved place. `GEO_COUNTRY_HEADER` (existing), and now
   `GEO_REGION_HEADER` and `GEO_CITY_HEADER` (e.g. CloudFront `CloudFront-Viewer-Country-Region-Name` /
   `CloudFront-Viewer-City`, Cloudflare `cf-region` / `cf-ipcity`). URL-decoded (CloudFront encodes non-ASCII).
2. **The GeoIP database** (`shared/service/stats/maxmind`): one `.mmdb` answers the country and, when it is a City
   edition, the region (first subdivision) and city, English names. Its city is used only when its country agrees
   with the chosen one, so an edge country never gets another country's city.
3. The organization's `expectedCountry` hint: a country, never a city.

Configuration (standalone server and the stats-record lambda):

| Variable | Default | |
|---|---|---|
| `GEOIP_DB` | — | path of the `.mmdb`. Unset: the first of `GeoLite2-City.mmdb`, `dbip-city-lite.mmdb`, `GeoLite2-Country.mmdb`, `dbip-country-lite.mmdb` in `GEOIP_DIR` |
| `GEOIP_DIR` | `.` then `./geoip` | where those names are looked for (the Docker image sets `/app/geoip`) |
| `GEO_CITY` | `on` | `off` keeps country-only lookups even with a City database (and ignores edge city headers) |
| `GEOIP_RELOAD` | `5m` | how often the server checks the file for a new version (`off` disables); a lambda is redeployed instead |
| `GEOIP_VENDOR` | `maxmind` | whose attribution a process that doesn't load the database shows (the AWS API lambda) |
| `GEO_REGION_HEADER`, `GEO_CITY_HEADER` | — | edge headers, as above |

A missing database stays non-fatal (clicks are stored as `UNKNOWN`, without a city); the server logs a hint. Only
the Country file present keeps today's behaviour exactly.

**Reload.** The server stats the file every `GEOIP_RELOAD`; a new size or modification time (the download script
replaces the file with an atomic rename) opens the new database and swaps it in with an atomic pointer. The old
one is memory-mapped, so it is closed only after a one-minute grace, when no lookup can still hold it. A file that
fails to open keeps the current database. No SIGHUP: the stat check is cheap and also picks up a file that appears
after start.

### Storage

`click_event.region` and `click_event.city` (VARCHAR(64), NULL = unknown; migration `0067_city_geo.sql`).
English names, cleaned (control characters and `|` dropped, at most 64 characters), kept only with a known country
and a city (a region alone is dropped). **Never coordinates**, accuracy radius, postal code or anything finer; the
IP rules are unchanged (no IP is stored). Bot clicks get their city like they get their country, and are excluded
from every reading like everywhere else.

**No daily aggregate table.** Countries have none either: since migration 0045 every statistic is a query on
`click_event` (docs/CLICK_EVENTS.md, decision A), and the rollup stays deferred until about 10M kept clicks. A
city table now would be a second write per click and a second source of truth for a breakdown the raw rows answer
in milliseconds at today's volume. When the rollup is built, `region`/`city` go into it like every other dimension.
Retention, partitions and archives need nothing new: the columns live on the partitioned parent.

### Collection: every click, reading is gated

Cities are **collected for every organization** and only **shown** with the plan's `cityStats`. The org's
entitlements aren't on the click path: resolving them is a recursive query, which would be one more query per
click on the server and in the stats lambda (or a cache with its own invalidation). Collecting for all also means
an organization that upgrades sees its cities from the history it already has, which is the stronger upsell.
The privacy cost is small: a city is coarser than the IP rules already accept, it is never shown without the
switch, and it ages out with the plan's retention like every other column. `GEO_CITY=off` turns collection off for
an installation that doesn't want cities at all.

### Plan switch `city_stats` (JSON `cityStats`)

Off on Free and Starter, on for **Pro and Enterprise**, the plans with `stats_level` 3 (the most detailed analytics
today). A boolean like `qr_stats`: composable in "Build your own plan" ($3/month), editable per bundle, grantable
(superadmin comp, and allowed as a Referral bonus milestone — `MilestoneFeatures`; the default formula doesn't
award it). It works at any `stats_level`: below 3 the summary carries the city breakdown and nothing else.

Enforcement:

* `/stats/summary`: `dims.city` only with the switch (summary otherwise unchanged). `filter=city:…` or
  `series=city` without it: **403** (the usual plan refusal, `service.ErrForbidden`).
* `/stats/export`: `breakdowns` rows of dimension `city` only with the switch; a city filter without it is a 403.
* `/stats/live`, `/stats/decay`: a city filter needs the switch (403).
* `GET /shorturls/{id}/stats`: `byCity` only with the switch (and `city` rows in its CSV).
* `GET /stats/geo`: the database status (`resolver`, `loaded`, `type`, `vendor`, `built`, `hasCities`, `city`,
  `cityDisabled`; `path` for a superadmin), for the UI.

### Breakdown value

A city value is `country|region|city` (`IL|Tel Aviv District|Tel Aviv`; the region may be empty: `DE||Berlin`), so
a name is never ambiguous (Springfield). The same string is the filter value (`filter=city:IL|Tel Aviv District|Tel Aviv`)
and the `value` of export rows. Clicks without a known city are not in the breakdown; percentages in the UI are of
all clicks (the country total), so the unknown share is visible as the gap.

### UI

A **Cities** card next to Countries (top 12, flag, city and region), labelled *approximate* with a tooltip
("mobile networks and VPNs often show the provider's city"). Clicking a country narrows the whole page, cities
included; clicking a city filters by it. It is in the comparison (the previous-period deltas), the breakdown over
time, the filter chips and the exports. Without the switch the card is a blurred sample with the usual
`UpgradeOrInvite` (field `cityStats`). When the server collects no cities (no City database, or `GEO_CITY=off`) the
card says so. The plan cards show "City-level analytics".

**Cities by country.** The country filter narrows the city breakdown on the server like every other one, so
clicking a country (list or map) shows only its cities; the Cities card header then names the country as a chip
("Cities · 🇮🇱 Israel ×"), and its × clears that country filter. The Countries card says "click one to see its
cities".

**Map** (`WorldMap`, under Sources and above Countries + Cities). Coloured on the weekday × hour heatmap's scale
(`heatStep`, the `heat-1..5` classes: one `--heat` custom property painted as a background by the heatmap and as a
fill by the map), with the same fewer → more legend and a readout of the country under the pointer (plus a native
tooltip: "Israel: 8 clicks"). Highlighted countries — the country filter and the countries of filtered cities — get
a thick outline in the ink colour (visible in every theme, whatever the fill), drawn on top; the others fade. It is
always shown at stats level 3, grey with a note when no click has a known country, and a blurred sample below
level 3.

*Why it had "disappeared":* it was drawn only when the period had a click with a known (ISO) country, and it sat
at the bottom of the breakdowns. Without a GeoIP database or a CDN country header (a local server, the e2e server)
every click is `UNKNOWN`, so the map was left out entirely; below level 3 the summary has no countries, so it was
missing even from the blurred teaser.

City dots on the map would need coordinates, which are deliberately not stored (see Storage): a follow-up would
use a city centroid table (e.g. from the GeoNames cities file), never the visitor's coordinates.

**Attribution.** The page footer shows the licence notice of the database in use (from `/stats/geo`), verbatim:
MaxMind — "This product includes GeoLite Data created by MaxMind, available from https://www.maxmind.com." (GeoLite
EULA, section 3); DB-IP — "IP Geolocation by DB-IP" linking to https://db-ip.com (CC BY 4.0). Kept in English on
purpose: it is a licence notice, not UI copy.

### Databases and licences (checked December 2026)

| | MaxMind GeoLite2 | DB-IP IP-to-City Lite |
|---|---|---|
| Licence | GeoLite EULA (free; account + licence key) | CC BY 4.0 |
| Redistribution | **No** without MaxMind's written consent (EULA 6.1) | **Yes**, with attribution |
| Attribution | required (example wording above) | required ("IP Geolocation by DB-IP", link) |
| Freshness | use a new release promptly; destroy old ones **within 30 days** of a newer release (EULA 6.3) | none (monthly releases) |
| Size (City) | ~60 MB | ~120 MB |
| Reader | `geoip2-golang` (`GeoLite2-City`) | `geoip2-golang` knows `DBIP-City-Lite`: same record layout (`country.iso_code`, `subdivisions[].names`, `city.names`) |
| Also forbidden | identifying a household, person or street address | — |

GeoLite City is "considerably less accurate" than MaxMind's paid City data (their own words); the "approximate"
label covers both. How the distribution handles the licences: docs/SETUP.md, "GeoIP database".

## API usage (audit log)

The same kind of view over the audit log — calls, failures, who, which routes, over time — is on the audit
pages ("API usage"): docs/AUDIT.md, "API usage analytics". It counts writes, sign-ins and background jobs,
not reads.

## Notes from the implementation

- Plan depth: breakdowns and hour charts need `stats_level` 3 (as geo/agent did before); level 2 gets the
  daily series, level 1 totals. To be revisited with pricing (referrers on Starter, say).
- The superadmin's Analytics page has a "This organization / All organizations" switch; link and
  campaign detail pages read platform-wide for a superadmin, so they work for any org's link.
- The server listens on `PORT` (default 8080); `STATS_PURGE_INTERVAL` (default 24h, `off`) runs the click job
  (retention since migration 0045, see CLICK_EVENTS.md).
- The old single-design QR endpoints (`/shorturls/:id/qr`) act on the link's first QR code; the
  `shorturl_qr` table is no longer read or written and can be dropped later.
- Apply `shared/db/migrations/0032_analytics_v2.sql` before running this branch on an existing DB.

## Scaling `click_dim_daily` (backlog, by size)

Writes stay narrow: one ~100-byte row per (key, day, dim, value), so a click rewrites only small rows. A wide
"one row per year" layout (as in the old `daily_count` idea) was rejected for this table. Postgres writes a
new copy of the whole row on every update, so a 366-column row (~3 KB) would be copied on every click. The table
is also sparse: most rows are long-tail values (referrers, UTM tags, countries) seen on a few days, so a
year-wide row would be mostly empty and save few rows. Small dims (device, OS, browser, source) produce few rows
either way.

Rough size: ~100–150 bytes per row with its index entry; e.g. 10k active links × ~20 values/day × 365 ≈ 70M
rows ≈ 10 GB/year, bounded by the per-plan history purge. Postgres handles this fine for (key, day) lookups.

Steps, in order, when the size calls for them (none changes the `/stats/summary` API):

1. **Pack closed months**: at about **10–20 GB** of `click_dim_daily`, or when queries over long ranges slow
   down. Closed data never changes, so it can be stored wide. A monthly job folds each (key, dim, value) of a
   finished month into one row, e.g. `click_dim_monthly(key, month, dim, value, days int[31])`, and deletes
   the daily rows. The summary reads daily rows for the open month and unpacks the packed rows for older ones.
   Up to ~30× fewer rows for old data. The purge then works on whole months for packed data.
2. **Partition by month** (`PARTITION BY RANGE (day)`): at about **50 GB**, or when the purge's DELETE
   causes bloat or vacuum load. Purge becomes `DROP`/`DETACH PARTITION` (instant, no dead rows), and each
   month's index stays small. The redirect write path is unchanged. A job creates the coming months'
   partitions ahead of time.
3. **Smaller columns**: `dim` as `smallint` (enum in code) instead of text, ~20–30% per row. Only worth it
   together with 1 or 2, since it needs a data rewrite anyway.
4. **Dedicated analytics store**: well beyond the above (hundreds of GB, or many millions of clicks a day).
   TimescaleDB compression (does step 1 automatically) or ClickHouse, fed from the same events.
   Ties into the backlog item to move stats writes off the redirect hot path.

## Conversions

Leads, sales and revenue credited to the click that brought the visitor: the Conversions section of
Analytics, `GET /stats/conversions` and its CSV export. See docs/CONVERSIONS.md.

## Backlog (not in this branch)

Unique visitors (daily hash of IP + UA), shareable public stats page, scheduled email
reports, AWS scheduled purge lambda, dropping the lifetime
useragent/country tables and `shorturl_qr`, purging personal links, per-plan choice of which breakdowns a level gets.

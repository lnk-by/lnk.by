# Click events: one raw row per click instead of counter tables

Status: **implemented** on branch `feature/click-events` (migration 0045, December 2026). Supersedes the
deferred "stats compaction" idea and the counter redesign in [STATS_COUNTERS.md](STATS_COUNTERS.md). The
"Design" and "Benchmark" sections are the proposal as measured; [What was built](#what-was-built) records
the decisions and where the code differs from the proposal.

## Problem

Today every click runs about six counter `UPDATE`s on shared rows (`total_count`, `daily_count`,
`hourly_count`, `useragent_count`, `country_count`, `click_dim_*`) in one pipeline. That has three costs:

* **Latency and contention.** All clicks on a popular link queue on the same rows. Under load this gives
  the long tail measured below: p99 up to 145 ms, worst case seconds.
* **Bloat.** Every update leaves a dead row version. The 250-column `country_count` grew from 6 MB to over
  100 MB in two minutes of load, and autovacuum has to keep cleaning it up.
* **Rigidity.** Each new dimension or resolution needs a new table and migration (the 31- versus
  366-column question). Counters can't answer distinct visitors, journeys, funnels or "drop these bot
  clicks after the fact", and a counter bug loses data for good.

## Design

1. **`click_event`**: one append-only row per click, `PARTITION BY RANGE (ts)`, one partition per month.
   Columns: ts, link id, org id, QR ref, country, referrer host, device, a truncated/hashed IP and a
   visitor id (small fixed-size values keep rows at about 190 bytes including indexes, and keep raw
   personal data out of the table).
   Indexes per partition: btree `(short_url_id, ts)` and `(org_id, ts)` only (BRIN was never used).
2. **The redirect writes one `INSERT`** and no counter updates. Hour/day click limits count the raw rows
   (0.4–1.7 ms for today's count on the hottest link).
3. **Charts read with `GROUP BY`**, grouping by `(ts AT TIME ZONE 'UTC')::date` with extended statistics
   on that expression, not `date_trunc('day', ts)` (which sorts and spills to disk).
4. **Partition upkeep**: a job creates next month's partition ahead of time (same pattern as the audit
   log) and sets `autovacuum_vacuum_insert_scale_factor ≈ 0.02` on each partition, so fresh rows become
   index-only-scannable quickly.
5. **Retention = `DETACH` + `DROP` of whole months** per plan (milliseconds, no WAL, no bloat), instead of
   `DELETE`.
6. **Later, when needed: a nightly `click_daily (short_url_id, day, org_id, clicks)`** built from closed
   days. Add it before about 10–15M kept clicks (about 1M clicks/month) on db.t3.micro, and serve
   org-wide and ≥30-day charts from it plus today's raw rows. **No hourly rollup**: with real link
   popularity skew it is about as big as the raw data.
7. **Migration**: backfill history from the existing counter tables so current charts keep their past,
   then remove the counter writes and tables.

Infrastructure note: production's RDS volume is 20 GB gp2 (`manage-infra.yml`); switch to gp3
(3,000 IOPS baseline at any size, slightly cheaper). 20 GB holds about 80M kept clicks.

## What was built

Decisions (December 2026):

* **A. Raw rows only, no rollup yet.** Every statistic is a query on `click_event`. All summary and export
  reads go through one internal layer (`shared/service/stats/query.go`: `clicksCTE`), so a nightly
  rollup can be put behind it later without changing the API or the UI (designed, deferred: see "Hourly
  rollup (deferred)").
* **B. Lifetime totals survive retention.** Before a month's partition is dropped, its clicks are added to
  `shorturl.archived_clicks` (its bot clicks to `archived_bot_clicks` too). Lifetime totals and total limits
  both count humans: `archived_clicks - archived_bot_clicks + count(*) FILTER (NOT bot)` (see "Click limits
  and bots"). The
  redirect still writes one `INSERT`.
* **C. Retention per plan, enforced on read.** Months are kept as long as the longest finite plan needs
  (`statsHistoryDays` + 30 days grace, at least 30). A shorter plan is enforced when stats are read:
  `ClampHistory` for summary and export, and the `since` argument of the per-link `Retrieve`. A dropped
  month that holds clicks of organizations whose plan keeps stats without limit is archived first, one
  gzip JSON Lines file per organization, then read back and verified (line count and SHA-256) and recorded
  in `click_archive`. Without `CLICK_ARCHIVE` such a month is kept and a warning is logged: nothing is
  discarded silently.
* **D. Start fresh.** No backfill: migration 0045 drops the counter tables and their data.

Schema (`shared/db/migrations/0045_click_events.sql`, mirrored in `create.sql`):

| column | |
|---|---|
| `ts` | partition key (monthly partitions `click_event_yYYYYmMM`) |
| `key` | the short link (the `shorturl` primary key) |
| `org_id` | the link's organization, read from `shorturl` at insert time |
| `bot` | bots are stored too: they are shown separately and don't count against click limits |
| `country`, `referrer`, `device`, `os`, `browser` | normalized as before (`ClickOf`); the referrer is a host |
| `qr` | a QR scan's ref; a ref not registered on the link is stored as `(unknown)`; NULL = not a QR scan |
| `ref`, `utm_source`, `utm_medium`, `utm_campaign` | visitor-supplied tags, sanitized and bounded to 64 characters |
| `region`, `city` | the visitor's first subdivision and city, English names (migration 0067, docs/ANALYTICS.md "Cities"); NULL = unknown; never coordinates |

Indexes are `(key, ts)` and `(org_id, ts)`. Partitions are created with
`autovacuum_vacuum_insert_scale_factor = 0.02`.

Differences from the proposal:

* **No IP and no visitor id yet.** Unique visitors need a privacy decision first (a salted hash rotated
  daily, or none at all). A nullable column can be added later without rewriting anything.
* **No foreign key to `shorturl`.** Triggers on `shorturl` keep `click_event` consistent instead: deleting
  a link deletes its clicks (a custom key created again starts from zero), and moving a link to another
  organization (or claiming a guest link) moves its clicks' `org_id`.
* **Grouping happens in the viewer's time zone** (`ts AT TIME ZONE $tz`), for the breakdowns too. They
  were per UTC day before. The summary's `dimsSince` and `dimsHourlySince` fields are gone, because every
  breakdown now has full resolution from the first click.
* **The per-day distinct-value cap is gone.** It existed to bound the counter tables. Raw rows grow with
  clicks, not with distinct values, and the summary still folds the long tail into `(other)` past the top
  100 values.
* **Limits.** `RetrieveValidSQL` counts rows only for the limits that are set. An unset limit is
  `2147483647`, so a common redirect reads no click rows. The day and hour are UTC. Only human rows
  count (see "Click limits and bots").
* **Partitions on demand.** The click job keeps two months ahead. If an insert still finds no partition
  (on AWS, where the job doesn't run), `Process` creates it and retries.

### How bots are detected

One function decides it everywhere (`botua.IsBot` in `shared/service/botua`, wrapped by `stats.IsBot`):
the click's `bot` column, click limits, click notifications (none for a bot), the page-exit beacon, and
a router's `device == "bot"`. Only the User-Agent is looked at; a click is a bot when any of these
says so:

1. **The user-agent parser** (`github.com/mileusna/useragent`): named crawlers (Googlebot, Bingbot,
   Applebot, YandexBot, …), any agent whose name contains "bot", and any agent carrying a URL
   (`+https://example.com/bot.html`, which GPTBot, AhrefsBot and most crawlers send).
2. **Link-preview fetchers** (`botua.IsPreviewCrawler`, the list `preview.IsCrawler` uses): WhatsApp,
   Telegram, Viber, Discord, Slack, Facebook, LinkedIn, … They are served the OG-tag page when a preview
   is cached, and redirected otherwise; either way they no longer count as a person.
3. **Scripts and the empty agent**: a blank User-Agent; command-line tools and HTTP libraries (curl,
   Wget, python-requests, Python-urllib, httpx, aiohttp, Go-http-client, okhttp, Java, Apache-HttpClient,
   libwww-perl, node-fetch, axios, undici, PostmanRuntime, HTTPie, Guzzle, …); headless browsers
   (HeadlessChrome, PhantomJS, Lighthouse); and a product token named like a crawler
   (`SomethingBot/1.0`, `Baiduspider/2.0`). A bare substring "bot" is deliberately not used: it would
   flag phone models such as "CUBOT X30"; the word must end a `name/version` token or stand alone.

**Known gap:** a bot that sends an ordinary browser User-Agent (email link scanners such as Outlook Safe
Links or Proofpoint, client-side previewers like iMessage and Signal, most scrapers that bother) is
counted as a person. Telling those apart needs behaviour (timing, IP ranges, JS), not the agent string.

### Click limits and bots

A link's `totalLimit`, `dailyLimit` and `hourlyLimit` (0 on input = none, stored as `2147483647`) count
**human clicks only** (`NOT bot`), so a limit agrees with what Analytics shows (Analytics excludes bots).

* **Bots never use up a limit**, but **once humans have used a limit up, the link stops for everyone**,
  bots included: the redirect answers 429 whatever the user agent. A bot on a link with one click left
  is let through and doesn't fire `link.limit_reached` (`notifyStmts` publishes nothing for a bot click).
* **Trade-off (this reverses the earlier "bots must count" rule in docs/ANALYTICS.md).** The bot flag is
  a self-declared user agent, so a visitor who pretends to be a bot is redirected without using up the
  limit while humans still have clicks left. Accepted: a redirect limit never hid the target (the first
  redirect reveals it, and it can be bookmarked), while counting bots let messenger and search crawlers
  eat a limit meant for people, and made "312 of 1,000 used" disagree with Analytics.
* **The 429 text** comes in the visitor's language (Accept-Language; en/ru/he, `limitMessages` in
  `shorturl`, picked by `visitorlang.Pick` like the password page until server i18n lands). The longest
  wait wins: total (no `Retry-After`), then day (until UTC midnight), then hour. That JSON text is what an
  API client gets; a browser gets the visitor page instead (below), with the same status and `Retry-After`.
* **Dropped months keep bots apart.** When retention drops a month it adds `count(*)` of the month to
  `shorturl.archived_clicks` and `count(*) FILTER (WHERE bot)` to `archived_bot_clicks` (migration 0058).
  Total limits, their usage and lifetime totals (`Counts`, the per-link stats' `total`)
  count `archived_clicks - archived_bot_clicks` plus the kept `NOT bot` rows, so a link's numbers don't
  jump when a month is archived and agree with Analytics. Months dropped **before** 0058 can't be split
  (their rows are gone): their bots stay counted as human, which can only make a total limit stop earlier,
  never later.
* **Per-link charts count humans too.** `GET /shorturls/:id/stats` (JSON and CSV, `stats.Retrieve`) counts
  only human clicks in `total` and in every series and breakdown (`byDay`, `byHour`, `byHourDate`,
  `byCountry`, the `os_*`/`browser_*` parts of `byAgent`), so the chart bars add up to `total` for the days
  they cover. Bots are counted apart: `bots` is their lifetime count (`archived_bot_clicks` plus the kept
  `bot` rows), and `byAgent["device_bot"]` their count within the series' window (the plan's history); the
  CSV has a `bots` row next to `total`.
* **Cost.** `NOT bot` isn't in the `(key, ts)` index, so the count reads the heap rows of the period (it
  mostly did already: recent partitions aren't all-visible). A partial index `(key, ts) WHERE NOT bot`
  would restore index-only scans if a limit check ever shows up in latency; not needed at today's volume.
* **Usage in the UI.** `GET /stats/totals` returns `limits: {key: {total?, day?, hour?: {used, limit}}}`
  for the links of the scope that have a limit, counted the same way. It is the link's own setting, not a
  statistic, so every plan gets it, whatever its `statsLevel`. Next to it, `today` and `hour` hold every
  link's human clicks since the start of the UTC day / hour (with or without a limit), but only for a plan
  with daily (`statsLevel` 2) / hourly (3) stats, like the Analytics series; a superadmin gets both. All of
  it comes from one query (`stats.Counts`), and the windows are the redirect's own: `db.DayStartUTC` /
  `db.HourStartUTC`, shared with `shorturl.RetrieveValidSQL`, so the list shows exactly what is enforced.
  The editor shows "312 of 1,000 clicks used"; the Links list's **Clicks** column has a period switch in its
  header — Total | Today | This hour (only the periods the answer carries; remembered in localStorage,
  `links.clicksPeriod`, falling back to Total when the plan no longer gives it). Sorting by Clicks sorts by
  the chosen period. A cell is the period's count, or `37 / 100` with a thin bar under it when the link has
  a limit for that period (amber from 80 %, red when used up; the "Limit reached" badge stays). ⚠ marks a
  cell when another period's limit is at 80 % or more. Hover or keyboard focus shows all periods —
  `Total 1,240 / 5,000 · Today 37 / 100 · This hour 3 (no limit)` — leaving out a period the plan doesn't
  give unless the link has a limit for it; the same text is the cell's accessible description. The logic
  is in `web/src/lib/clickLimits.ts` (`availablePeriods`, `linkClicks`, `clicksCell`, `warnPeriods`, …).

Operations:

* The click job runs in the standalone server every `STATS_PURGE_INTERVAL` (default `24h`; `off`
  disables it). It creates partitions ahead, folds expired months into `archived_clicks`, archives them
  where needed and drops them. It also deletes the flagged-attempt events older than 400 days
  (`blocked_event`, docs/FRAUD_EVENTS.md).
* `CLICK_ARCHIVE`: `s3://bucket/prefix/` or `file:///absolute/dir/` (the same store types as
  `AUDIT_ARCHIVE`). Files are `clicks/YYYY/MM/org-<id>.jsonl.gz`.
* On AWS the lambda `aws/stats/retention` runs the same job once per invocation, on an EventBridge
  schedule of `rate(1 day)` (deploy it with "🧹 Click retention lambda" in Manage Application). Its
  archive is the GitHub environment variable `CLICK_ARCHIVE` (`s3://bucket/prefix/`). Use a private
  bucket: the deployment's `S3_BUCKET` is publicly readable. The deploy grants the lambda's own role
  GetObject/PutObject on that prefix (docs/AWS_IAM.md). Unset, the months of unlimited-history plans are kept.


### When a link can't redirect (visitor page)

`shared/service/unavailable` answers every visit that can't redirect, for both entry points (the
server's `/go/:id` gin route and the AWS redirect lambda), so they behave the same.

**Content negotiation.** A request whose `Accept` names `text/html` (a browser) gets a small
self-contained HTML page; anything else (curl, API clients, integrations) gets exactly the JSON body it
always got. The status is the same either way:

| Case | Status | Page (en) | JSON body |
|---|---|---|---|
| unknown code (or a deleted link) | 404 | Link not found | `{"error":"no … found"}` |
| expired (past `validUntil`) | 404 | This link has expired | same |
| not active yet (before `validFrom`) | 404 | This link isn't active yet — It will start working at *time* | same |
| turned off (status `cancelled`) | 404 | This link is unavailable | same |
| hourly / daily limit used up | 429 + `Retry-After` | This link has reached its hourly (daily) click limit — It will work again at *time* (= the `Retry-After` instant) | the 429 text above |
| lifetime limit used up | 429 | This link has reached its click limit | the 429 text above |
| server error | 500 | Something went wrong on our side. Please try again. | `{"error":"…"}` |

Links have no moderation state today (URL risk screening refuses an unsafe target when the link is
created; the `shorturl.status` CHECK has no `blocked`); `Classify` would show a blocked one as "unavailable".

* **One extra lookup, only on the failure path.** The redirect's query (`RetrieveValidSQL`) can't say why
  it found nothing, so a browser's 404 runs one more query (`shorturl.LookupState`: status and validity
  window, compared with the database clock). A working redirect and an API client never pay it. The
  target and the owner are never read or shown.
* **Times in the visitor's time zone.** The instant is a `<time datetime="…Z">` with a UTC fallback text;
  a tiny inline script formats it with `Intl.DateTimeFormat` in the page language (time only when it is
  today, else date and time). No template data goes into the script.
* **The page.** One embedded `html/template` (everything escaped), inline CSS, light and dark
  (`prefers-color-scheme`), mobile-friendly, `lang` + `dir` (`rtl` for he), `<meta name="robots"
  content="noindex">`, `Cache-Control: no-store`. en/ru/he strings (`catalog` in `unavailable/page.go`),
  language by `visitorlang.Pick` (shared with the password page and the 429 text).
* **Footer growth hook.** "Make your own short links free — lnk.by", linking to the web app: the first
  `APP_BASE_URL` entry, else the request's own origin. On every plan for now. **Future paid perk:** remove
  the footer, or show an org-branded "unavailable" page (the org's own landing page, like a custom password
  page) — not built.

## Flows (migration 0048)

Where visitors went next from a router or a landing page is recorded on the click log too
([FLOWS.md](FLOWS.md)): four nullable columns on `click_event` (`to_router`, `to_page`, `from_router`,
`from_page`), a click row of the picked link for each router hop, and a sibling table `exit_event` for exits that
are not clicks (a page's tel:/mailto:/URL exits, a router's password-protected branch). `exit_event` has a
partition per month next to `click_event`'s, created by the same `click_ensure_partition`, dropped in the same
transaction and archived in the same file (exit lines after the click lines; `click_archive.exits`). The flow report
is a query on both, like every other statistic.

## Hourly rollup (deferred)

Designed and built in December 2026, then reverted on purpose: at today's volume it is pure optimization
with real cost. Build it again when kept clicks approach about 10M (about 1M a month on db.t3.micro), or a
dashboard gets slow. Until then every count reads raw rows. The reverted implementation is commit 92bbe60
(revert follows it on feature/click-events).

**Why hourly, not the benchmark's daily.** Charts are drawn in the viewer's zone and there is no organization
zone, so a UTC-day bucket can't be split into local days (for UTC+2, clicks between 00:00 and 02:00 local
land on the previous day). A UTC hour maps onto one local hour in every whole-hour zone. Viewers in zones with
a non-whole-hour offset (India, Iran, Nepal, parts of Australia) read raw rows. Benchmark at 50M clicks:
org-365d by day 7.2 s raw, about 0.2 s from an hourly per-link rollup with a covering index; about 3 GB.

**Shape.**

* `click_hourly (key, hour TIMESTAMPTZ, org_id, clicks INT, bots INT, PRIMARY KEY (key, hour))` plus
  `(org_id, hour) INCLUDE (key, clicks, bots)`; `click_rollup_state (through)`: the table holds every hour
  before the mark. Counts only: breakdowns, visitors, QR scans and exports keep reading raw rows (a daily
  breakdown table can follow if they become the slow part).
* **Built by the click job** (first step of `RunRetention`): hours closed an hour ago, recomputing the last
  24 hours before the previous mark (delete + insert from raw), so clicks recorded late (an AWS retry)
  count; the first run rolls up every kept click; an advisory lock serializes runs.
* **Read by** the summary's totals, bots, day/hour series and per-link/per-campaign counts, and by
  `/stats/totals`: the rollup before the mark, raw rows after it (the split is passed as a parameter so
  partition pruning still works). The per-link `/shorturls/:id/stats` and the redirect's limits stay raw.
* **Kept in step:** the `shorturl_click_events` trigger deletes/moves a link's rollup rows with its clicks;
  dropping a month deletes its rollup rows in the transaction that folds it into `archived_clicks`.
* **Tests that mattered:** identical counts and series raw vs rolled up in UTC, Asia/Jerusalem,
  America/New_York and Asia/Kolkata; counts survive deleting raw rows older than the recheck window
  (proves the rollup is read) while breakdowns don't; a late click counts after the next run, a rerun
  doesn't double count. Every test that runs the click job must also truncate the two new tables.
* **Limit:** a click recorded more than 24 hours late, for an hour already rolled up, is only in the raw rows
  (breakdowns and exports show it, counts don't).

## Visitors (unique and returning)

`click_event` holds no IP address. To count people anyway, each click gets an anonymous **visitor
code** (`click_event.visitor BIGINT`, migration 0046):

```
visitor = first 8 bytes of HMAC-SHA256(secret, ip \0 browser)
```

* **The secret belongs to one organization and one counting period** (`visitor_secret`; organization
  NULL for guest links). A different organization gets a different code for the same person, so codes
  can't be joined across tenants. When the period ends the secret is wiped (an hour after, for clicks
  in flight; the row stays for its bounds). From then on nobody, including us, can recompute a code
  from an IP address: the stored codes are anonymous.
* **Periods** are day, week (Monday), month, quarter and year, aligned to the calendar in UTC. Up to a
  week `browser` is the full User-Agent. For longer periods it is the device, OS and browser family,
  so a browser update doesn't make a new visitor.
* **Who picks the period.** The superadmin sets the platform default in System settings
  (`visitors.period`, default `month`). An org admin may choose another in Settings → "Visitor counting
  period" (`PUT /organizations/{id}/visitor-settings`, `null` = the default). The plan caps both:
  `entitlement.max_visitor_period_days` (1, 7, 31, 92, 366; the defaults are a day for plan 0, a month
  for 1, 3 months for 2, a year for 3). A shorter period is more private, a longer one counts across
  longer ranges.
* **A change takes effect now.** When the period that applies changes (an org admin's choice, the
  default, or the plan), the open secret is wiped and the next click starts a new one. Visitors before
  and after the change are counted apart. Processes cache secrets and re-check every 5 minutes.
* **The secrets are encrypted** with AES-GCM under `VISITOR_KEY` (any string; hashed to a key) or,
  without it, a key derived from `SESSION_SECRET`. With neither, they are stored in plain and a warning
  is logged. A secret that can't be decrypted (the key changed) is closed and a new one started.

Counting (`Summary.visitors`, `Summary.returning`, level 1 and up):

* **Unique** = distinct codes of the human clicks in range. A person counts once per period: a range
  across two months counts someone who came in both twice.
* **Returning** = of those, visitors whose first click in their period (looked up to a year back) was
  on an earlier local day. With a day period nobody is returning; the dashboard says so.
* At stats level 3 the same counts come as a `visitors` pseudo-dimension (`unique`, `returning`) in
  `dims`, `dimsByDay`, `dimsByHourDate` and `dimsByHour`. The dashboard offers it as "Visitors" in the
  line picker of the time charts, not in the breakdown card. Weekly points add up days, so the line is
  labelled "daily, summed per week".
* `visitorPeriods` lists the organization's periods overlapping the range, for the "counted per month"
  note.
* The export (`/stats/export`) has `visitors` and `returning` per row of links, daily and hourly, and
  `visitors` in breakdowns, counted the same way. Rows don't add up: a person in two rows is in both.

Follow-ups:

* The lambdas need `VISITOR_KEY` (or `SESSION_SECRET`) in their environment, else they store secrets
  in plain. Belongs with moving secrets to SSM / Secrets Manager.
* The click job wipes expired secrets (the standalone server's loop, or the `aws/stats/retention`
  lambda on AWS); a secret is also wiped when the next one is created.

## Benchmark

The numbers behind this design. Scripts to reproduce them are in [bench/click-events/](bench/click-events/).

Date: 2026-12-21. Everything ran against a throwaway PG 16.16 instance used only for this test.

### TL;DR verdict

* **Write path: raw insert wins.** One `INSERT` per click handled **10.5–13.8k clicks/s, p95 2.2–3.3 ms**. Today's 6-statement counter batch handled **1.7–3.2k clicks/s, p95 24–47 ms, p99 75–145 ms, max 0.4–3.3 s**. The counter numbers suffer from row-lock queues on hot links. Adding back just one hot-row `UPDATE total_count` next to the insert halves throughput (5.8–7.6k/s) and raises p95 to 10–13 ms. On gp2, commit fsync will be the real ceiling for both, but the gap from hot-row contention stays.
* **Read path: raw queries are fine on db.t3.micro up to about 10–15M clicks kept (about 1M clicks/month).** At that size, per-link charts take milliseconds. The org-wide 365-day chart for the biggest org takes about 1.6 s CPU and reads about 110 MB. The current month's partition (about 140 MB at 10M) still fits in the roughly 700 MB that 1 GB RAM leaves for cache.
* **At 50M rows, the heavy queries become disk-bound.** These are org-wide or hot-link queries, and country/uniques breakdowns for a big org over 30 days. Each reads 200–540 MB, and one month (about 700 MB) no longer fits in RAM. On baseline gp2 that means **roughly 8–20 s even with ideal sequential I/O, and minutes with random I/O.** Per-link queries for normal links stay fast at 50M: under 60 ms and under 5 MB read.
* **The rollup to add is a *daily* per-link rollup, not an hourly one.** An hourly (link, hour) rollup barely compresses the long tail: 3.5 clicks/row, 14.5M rows and 3.2 GB at 50M, which is about the size of the raw indexes. A daily (link, day) rollup has 25 clicks/row, 1.95M rows and 314 MB. It answers org-365d in 79 ms (17 MB) and link-365d in 0.2 ms. Building one closed month from raw takes 4 s at 50M; building yesterday takes 0.3 s. Keep raw rows for hour-resolution and recent (≤30-day) per-link views and drill-downs.
* **Retention: dropping a partition is clearly the right way.** DETACH+DROP takes 20–50 ms, writes no WAL and frees the space immediately. DELETE of a month at 50M took 5.5 s plus 4.5 s of VACUUM and wrote 950 MB of WAL. Afterwards, 596 of 723 MB was still allocated (empty heap plus bloated indexes).

Rule of thumb for db.t3.micro: **without a rollup, the rows a dashboard query touches must stay under about 1–2M (index-only) and the hot partition must fit in RAM.** That means fewer than about 1M clicks/month, or about 15M kept for 13 months. Above that, serve every org-wide or ≥30-day chart from `click_daily`, or use a bigger instance class.

### Setup (exact)

| item | value |
|---|---|
| Postgres | 16.16 (Ubuntu build), fresh `initdb`, `--locale=C`, `timezone='UTC'` |
| CPU | `taskset -c 0,1` (2 cores of an i7-10510U laptop, up to 4.9 GHz turbo); pgbench clients pinned to other cores (`taskset -c 4-7`) |
| memory settings | `shared_buffers=256MB`, `effective_cache_size=512MB`, `work_mem=4MB`, `maintenance_work_mem=64MB`, `max_parallel_workers_per_gather=1`, `max_parallel_workers=2`, `max_worker_processes=4`, `wal_buffers=8MB`, `max_wal_size=2GB`, `random_page_cost=4`, `synchronous_commit=on`, autovacuum on (defaults) |
| disk | local NVMe SSD (so **not** gp2). Host has 31 GB RAM, so the OS page cache was warm in every run (see caveats) |
| schema | `click_event(ts timestamptz, short_url_id uuid, org_id uuid, qr_ref smallint, country char(2), referrer_host text, device smallint, ip_hash bytea(8), visitor_id bytea(8)) PARTITION BY RANGE (ts)`, 15 monthly partitions (13 months back plus current and next). Per partition: btree `(short_url_id, ts)`, btree `(org_id, ts)`, BRIN `(ts)` |
| data | 5,000 links, Zipf(1) by rank. Hottest link ≈11% of all clicks; top 10 ≈32%. 200 orgs; "big org" = 1,252 links = 30.4% of clicks. 20 countries (skewed), 10 referrers, 15% QR, 3M ip_hash and 2M visitor_id values. 395 days of data, **appended in timestamp order** (like real traffic) |
| counter variant | the real tables from `shared/db/create.sql` (`total_count`, `daily_count`, `hourly_count`, `useragent_count` 25 cols, `country_count` 250 cols) plus `click_dim_daily/hourly`, and the real statements from `shared/service/stats/stats.go` + `dims.go` (`dimStmt`). Sent as BEGIN + 6 statements + COMMIT in **one pipeline** (= `db.BulkExec`) |
| write load | `pgbench -M prepared -c 20 -j 4 -T 120`, link picked by `random_zipfian(1,5000,1.01)`; p95 computed from per-transaction logs |

### Results

#### Size

| rows | heap | indexes (2 btree + BRIN) | total | bytes/row (heap + idx) | load time (generate_series, 2 cores) |
|---|---|---|---|---|---|
| 10M | 1069 MB | 776 MB | 1.85 GB | 112 + 81 = **193** | 70 s insert + 26 s index/vacuum |
| 50M | 5345 MB | 3874 MB | 9.2 GB | 112 + 81 = **193** | ≈8 min + 90 s |

BRIN on ts is 0.4 MB in total and was never chosen; partition pruning already does its job, so it can be dropped. A 20 GB gp2 volume fills at about 80M rows, once WAL, temp and rollups are counted.

#### 1. Write path (20 clients, 120 s each)

| variant | rows in table | clicks/s | p50 | p95 | p99 | max | WAL/click |
|---|---|---|---|---|---|---|---|
| raw `INSERT` into click_event | 10M | **10,476** | 1.7 ms | **3.3 ms** | 5.6 ms | 31 ms | ≈400 B |
| raw `INSERT` into click_event | 50M | **13,785** | 1.4 ms | **2.2 ms** | 2.7 ms | 23 ms | ≈410 B |
| raw INSERT + `UPDATE total_count` (1 pipeline) | 10M | 5,791 | 1.6 ms | 13.1 ms | 36.6 ms | 265 ms | ≈500 B |
| raw INSERT + `UPDATE total_count` (1 pipeline) | 50M | 7,571 | 1.2 ms | 10.6 ms | 30.2 ms | 137 ms | ≈510 B |
| **current counters** (6 stmts, 1 pipeline) | n/a | 1,703 | 4.2 ms | **47 ms** | 145 ms | **3.3 s** | ≈1.7 KB |
| **current counters** (second run) | n/a | 3,197 | 3.0 ms | 24 ms | 76 ms | 0.4 s | ≈1.6 KB |

The two counter runs differ by about 2× (laptop turbo/thermal noise; the counter tables don't depend on click_event's size). Take both as a range.

**Counter dead-tuple / autovacuum effects.** In each 120 s run, every counter table was autovacuumed twice. Most updates were HOT, which is what keeps it alive: 97–99% for the narrow tables. **`country_count` (250 int columns, about 1 KB rows) managed only 69% HOT updates and grew from 6 MB to 100–136 MB in 2 minutes**, with 24–27k dead tuples on 5k live rows. `click_dim_daily` grew 0→19 MB with 14–20k dead tuples. The long latency tail comes from row-lock queues: all 20 clients wait on the same 6–11 rows of the hottest link, and that cost scales with burstiness, not with volume. Raw inserts take no shared row locks at all.

Inserting into a partitioned table whose existing data is 50M rows costs nothing extra: only the current partition's two indexes are maintained.

#### 2. Read path (EXPLAIN ANALYZE, BUFFERS)

"Cold" means right after a Postgres restart (empty shared_buffers, but warm OS cache; see caveats). "Pages" are the 8 KB blocks the cold run fetched; **that is what would come off disk on a real t3.micro** once the data is bigger than RAM.

gp2 estimate for the cold read (20 GB gp2 = 100 IOPS baseline, 3,000 burst):

* "seq" = pages ÷ 3,200/s. This assumes perfect 256 KB merged I/O at 100 IOPS (25 MB/s), which is optimistic.
* "burst" = pages ÷ 3,000/s (random 8 KB at burst IOPS).
* "random" = pages ÷ 100/s. This is the worst case, all 8 KB random reads at baseline.

| query | rows | warm ms | cold ms | pages read cold (MB) | gp2 seq / burst / random (s) |
|---|---|---|---|---|---|
| link (rank 50) 30d by day | 10M | 0.9 | 2.4 | 18 (0.1) | 0 / 0 / 0.2 |
| | 50M | 3.9 | 5.9 | 53 (0.4) | 0 / 0 / 0.5 |
| link 30d by hour | 10M | 1.1 | 1.1 | 18 | 0 / 0 / 0.2 |
| | 50M | 4.1 | 4.3 | 53 | 0 / 0 / 0.5 |
| link 365d by day | 10M | 10 | 16 | 153 (1.2) | 0.05 / 0.05 / 1.5 |
| | 50M | 45 | 57 | 567 (4.4) | 0.2 / 0.2 / 5.7 |
| hot link (11%) 30d by day | 10M | 39 | 49 | 420 (3.3) | 0.1 / 0.1 / 4.2 |
| | 50M | 201 | 237 | 2,070 (16) | 0.6 / 0.7 / 21 |
| **hot link 365d by day** | 10M | 532 | 603 | 5,058 (40) | 1.6 / 1.7 / 51 |
| | 50M | **2,616** | 2,837 | 25,100 (196) | **7.8 / 8.4 / 251** |
| big org (30%) 30d by day | 10M | 119 | 122 | 1,148 (9) | 0.4 / 0.4 / 11 |
| | 50M | 540 | 562 | 5,686 (44) | 1.8 / 1.9 / 57 |
| **big org 365d by day** | 10M | 1,604 | 1,766 | 13,861 (108) | 4.3 / 4.6 / 139 |
| | 50M | **7,174** | 7,125 | 69,143 (540) | **21.6 / 23 / 691** |
| big org 30d by country | 10M | 78 | 100 | 10,749 (84) | 3.4 / 3.6 / 107 |
| | 50M | 442 | 468 | 53,733 (420) | 16.8 / 17.9 / 537 |
| uniques, link 30d | 10M | 3.1 | 11.5 | 1,593 (12) | 0.5 / 0.5 / 16 |
| | 50M | 15.5 | 51 | 7,827 (61) | 2.4 / 2.6 / 78 |
| uniques, hot link 30d | 10M | 70 | 116 | 10,803 (84) | 3.4 / 3.6 / 108 |
| | 50M | 534 | 579 | 53,995 (422) | 16.9 / 18 / 540 |
| limit check: hot link, today | 10M | 0.4 | 0.5 | 12 | 0 |
| | 50M | 1.5 | 1.7 | 38 | 0 |
| all-time total, hot link | 10M | 114 | 125 | 5,469 (43) | 1.7 / 1.8 / 55 |
| | 50M | 695 | 618 | 27,166 (212) | 8.5 / 9.1 / 272 |

Plans: every by-day/by-hour count is an index-only scan on `(short_url_id|org_id, ts)` with no heap fetches. Country and uniques are bitmap heap scans. For the big org or the hot link these touch nearly every heap page of the month, so a (link, ts) index cannot help them; only a rollup or a covering index would.

Two gotchas showed up in the plans and need fixing whichever design is chosen:

1. **`GROUP BY date_trunc('day', ts)` on timestamptz** is STABLE, so Postgres has no group-count statistics. It estimates about 1 group per row and chooses Sort + GroupAggregate. With `work_mem=4MB` that sort spills: **650 MB of temp I/O for org-365d at 50M**, which on gp2 doubles the I/O. Rewriting as `GROUP BY (ts AT TIME ZONE 'UTC')::date` with `CREATE STATISTICS ... ON ((ts AT TIME ZONE 'UTC')::date) FROM click_event` gives a HashAggregate (45 kB of memory, no temp). That made the query 4.3 s serial / 2.6 s with 1 parallel worker, against 7.1 s. That re-run happened after the retention test had removed 2 of the 13 months, so the comparison is indicative. A viewer-time-zone variant needs the same trick per expression, or bucketing in the app.
2. **Visibility map lag.** Rows just inserted into the current partition are not all-visible until autovacuum runs. By default autovacuum waits for inserts equal to 20% of the partition. After the write tests (0.9M fresh rows in a 5M-row partition, autovacuum not yet triggered), the index-only scan on the current partition did heap fetches: **70k extra pages** for org-365d. For click_event partitions, set `autovacuum_vacuum_insert_scale_factor` to about 0.01–0.02.

#### 3. Rollups

| | 10M raw | 50M raw |
|---|---|---|
| **hourly** rollup `(short_url_id, hour, org_id, clicks)`, PK plus covering `(org_id,hour) INCLUDE (clicks)` | 4.6M rows, 1,006 MB (**2.2 clicks/row**) | 14.5M rows, **3,160 MB** (3.5 clicks/row) |
| **daily** rollup `(short_url_id, day, org_id, clicks)`, PK `INCLUDE (clicks)` plus covering org index | 1.39M rows, 227 MB | 1.95M rows, **314 MB** (25.6 clicks/row) |
| build hourly for 1 closed month from raw | 2.8 s | 10.5 s |
| build daily for 1 closed month from raw | 1.3 s | 4.1 s |
| build 1 closed day (yesterday) hourly from raw | 0.12 s | 0.32 s |
| rebuild full hourly history | 46 s | 186 s |

| query on rollup | rows | warm ms | cold pages read | gp2 seq / random (s) |
|---|---|---|---|---|
| big org 365d by day from **hourly** rollup (first try: plain btree, heap not clustered) | 10M | 600 | 43,706 | n/a (worse than raw) |
| big org 365d by day from hourly rollup (covering index) | 10M | 203 | 6,499 | 2.0 / 65 |
| | 50M | 581 | 20,210 | 6.3 / 202 |
| big org 365d by day from **daily** rollup | 10M | 64 | 1,718 | 0.5 / 17 |
| | 50M | **79** | **2,193** | **0.7 / 22** |
| hot link 365d from hourly / daily rollup | 50M | 4.2 / **0.2** | 61 / 6 | ≈0 |
| link (rank 50) 365d from hourly / daily rollup | 50M | 4.3 / **0.2** | 62 / 6 | ≈0 |

Compared with raw at 50M, the daily rollup cuts org-365d from 7.2 s and 540 MB read to **79 ms and 17 MB**, and hot-link-365d from 2.6 s to 0.2 ms. The hourly rollup only cuts org-365d to 0.6 s and 160 MB. Most of the 5,000 links get under one click per hour, so an hour bucket holds about one row's worth of data. An org-level daily rollup (org, day) would be smaller still (about 73k rows/year), if org dashboards dominate.

#### 4. Retention: one month

| | 10M (785k rows, 145 MB partition) | 50M (3.9M rows, 723 MB partition) |
|---|---|---|
| `DELETE ... WHERE ts in month` | 0.55 s | 5.45 s |
| `VACUUM` afterwards | 0.52 s | 4.46 s |
| space still allocated after DELETE + VACUUM | 85 MB of 145 MB | **596 MB of 723 MB** (291 MB empty heap plus 304 MB index bloat) |
| WAL generated (DELETE + VACUUM) | n/a | **≈950 MB** |
| `ALTER TABLE ... DETACH PARTITION` + `DROP TABLE` | **2 ms + 19 ms** | **2 ms + 46 ms** |
| space after DROP | all returned | all returned |

### Caveats (read before trusting absolute numbers)

* **Disk.** The test ran on local NVMe, and the host's 31 GB RAM kept the whole dataset in OS page cache. "Cold" only emptied shared_buffers; dropping the OS cache needs root, which wasn't available. So *cold ms ≈ warm ms* here. On a real t3.micro (1 GB RAM: 256 MB shared_buffers plus about 400–500 MB OS cache), anything beyond about 700 MB of working set comes off gp2. That is why the *pages read* column and the gp2 estimates are the numbers that matter, not the ms. The real figure falls between the "seq" and "random" bounds. A freshly built btree (as here) is close to sequential. An index grown organically by inserts gets fragmented leaves, so expect the middle-to-high end. gp2 burst (3,000 IOPS, starting with 5.4M credits, refilled at 60 IOPS-credits/s for 20 GB) hides this until a heavy dashboard drains the credits.
* **Commit latency.** Local fsync costs microseconds; an EBS fsync costs about 0.5–2 ms, and every commit pays at least one. With group commit at 20 clients, expect the raw-insert ceiling on gp2 to be closer to **1–3k inserts/s than 10k**, and the counter variant lower still. Both are far above realistic traffic: 50M clicks/year ≈ 1.6/s on average, maybe 100/s at viral peaks.
* **CPU.** The test had no CPU-credit throttling. t3.micro's baseline is **10% per vCPU**. RDS starts T3 in *unlimited* mode by default, so it doesn't throttle, but sustained load bills surplus vCPU-hours. In *standard* mode, once credits run out, everything becomes about 5–10× slower. The Xeon behind t3 also runs about 1.3–1.5× slower single-threaded than this laptop's turbo. Multiply the warm-ms column by roughly 1.5 (unlimited) or 10 (standard, no credits).
* **Data shape.** Synthetic data, uniform over 395 days with no growth trend. The real current month would be the largest, which makes the "current partition fits in RAM" threshold arrive sooner. One country/referrer distribution was used, and visitor_id was random rather than per-link sticky.
* **Run-to-run noise** on this laptop is up to about 2× for the write tests (see the two counter runs). Treat ratios as reliable and absolute values as ±30–50%.
* The counter benchmark used fixed day/hour/country column names (as the real code does within any one hour) and no QR refs (`qr_code` was empty), so it slightly *favours* the counter variant.

### Recommendation

1. Write one `click_event` row per click, monthly partitions, and drop old partitions for retention. Keep only `(short_url_id, ts)` and `(org_id, ts)` btrees; skip BRIN. Set `autovacuum_vacuum_insert_scale_factor` to about 0.02 on partitions. Drop the hot-row counter UPDATEs from the redirect path: they are the source of the p99 and max latency and of the bloat.
2. Hour/day limit checks can read the raw table directly: a count for today on the hottest link takes 0.4–1.7 ms, 12–38 pages.
3. Add a nightly `click_daily (short_url_id, day, org_id, clicks [+ country/referrer dims if needed])` built from closed days (0.3 s/day at 50M). Serve every range ≥30 days and every org-wide chart from it, plus today's raw rows. Serve hour-resolution charts (≤30 days) and drill-downs from raw. Do this before about 10–15M kept rows (about 1M clicks/month) on db.t3.micro. Beyond 50M rows, also put the 30-day country and uniques breakdowns for big orgs and hot links on the rollup: they read the whole month's heap.
4. Use `GROUP BY (ts AT TIME ZONE 'UTC')::date` with extended statistics, or pre-bucketed columns, rather than `date_trunc('day', ts)`. Otherwise every large aggregation spills to disk at `work_mem=4MB`.
5. Skip the hourly per-link rollup: at this link-popularity skew it costs as much space as the raw data it replaces.

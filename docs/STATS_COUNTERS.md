# Click counters — time-bucketed redesign (design)

> **Superseded** (December 2026) by [CLICK_EVENTS.md](CLICK_EVENTS.md): one raw, monthly-partitioned
> row per click replaces these counter tables. This document still describes what runs today, until
> that change is implemented.

Status: **implemented** (migration 0005). Analytics v2 builds on these counters: per-day breakdowns,
a bot-only hourly counter, the `/stats/summary` endpoint and the history purge are in
`docs/ANALYTICS.md`.

## The problem

Today the stats live in three tables keyed by the short-URL key **only**:

- `total_count(key, total)`
- `daily_count(key, day001 … day366)` — columns are **day-of-year**
- `hourly_count(key, hour00 … hour24)` — columns are **hour-of-day**

Each click does `+1` on the bucket for the current hour-of-day / day-of-year. Because the
**period is not part of the key, the buckets accumulate forever** and are reused:

- **`hourly_limit` is broken after day 1.** There are only 24 hour-of-day columns and every
  day reuses them, so `hour14` is *every* day's 2 pm clicks summed. The "per-hour" limit
  becomes "total clicks ever in the 2 pm hour," and once exceeded it never recovers.
- **`daily_limit` is broken after ~1 year.** 366 day-of-year columns are unique within a
  year (so it works for ~12 months), but next year the same `day045` already holds last
  year's clicks.
- **`total_limit` is fine** — a lifetime counter is exactly what a lifetime cap needs.

Root cause: one set of tables is doing two incompatible jobs — a **histogram** (accumulate
by bucket, good for stats) and a **fixed-window rate limiter** (reset each period, good for
limits) — and the limit code assumes the second while the schema does the first.

## Goals

1. Correct per-hour and per-day limits.
2. Full, retained history, queryable across periods ("2 pm across days", "Oct 15 across
   years").
3. O(1) reads and writes on the hot path (every redirect touches these).
4. Tiered retention: hourly kept months, daily kept years, total kept forever.

## Design: put the period in the key

Keep **three materialized tables**, incremented on write (same write fan-out as today), but
add the period to each table's primary key so buckets no longer collide across time.

### `total_count` — unchanged

```
total_count(key TEXT PRIMARY KEY, total INT)
```
Lifetime counter. Serves `total_limit`. Retained **forever** (one row per key).

### `hourly_count` — add `bucket_date` to the PK

```
hourly_count(
  key         TEXT,
  bucket_date DATE,            -- the calendar date (NEW, part of PK)
  hour00 INT, … hour23 INT,    -- clicks per hour of THIS date
  PRIMARY KEY (key, bucket_date)
)
```
- **Write:** upsert the `(key, today)` row, `hour{H} += 1`.
- **Hourly limit:** read `hour{now}` from the `(key, today)` row — a PK point lookup.
- **"2 pm across days":** `SELECT bucket_date, hour14 FROM hourly_count WHERE key = $1 ORDER BY bucket_date`. Exact, because `bucket_date` is a real calendar date.
- **Size:** at most **one row per key per active day** (intra-day click volume adds no rows).
- Retained **months** (see Retention).

### `daily_count` — add `(yr, mon)` to the PK, columns by day-of-month

```
daily_count(
  key TEXT,
  yr  INT,                     -- year  (NEW, part of PK)
  mon INT,                     -- month (NEW, part of PK)
  d01 INT, … d31 INT,          -- clicks per day of THIS month
  PRIMARY KEY (key, yr, mon)
)
```
- **Write:** upsert the `(key, thisYear, thisMonth)` row, `d{DD} += 1`.
- **Daily limit:** read `d{today}` from `(key, thisYear, thisMonth)` — a PK point lookup.
- **"Oct 15 across years":** `SELECT yr, d15 FROM daily_count WHERE key = $1 AND mon = 10 ORDER BY yr`.
- **Size:** at most **one row per key per active month** (~36M rows for 1M keys over 3 years).
- Retained **years**.

> **Why (year, month) + day-of-month — and not the other two candidates.** The original table
> was 366 **day-of-year** columns with no year, which is what made it accumulate across years.
> Adding a year gives three candidates:
>
> | design | rows | cols | "Oct 15 across years" |
> |---|---|---|---|
> | A. `(key, yr)` + `day001…day366` (day-of-year) | ~3M | 366 | ❌ wrong |
> | B. `(key, yr, mon)` + `d01…d31` (day-of-month) **← chosen** | ~36M | 31 | ✅ exact |
> | C. `(key, yr)` + `md0101…md1231` (calendar month-day) | ~3M | 366 | ✅ exact |
>
> **The leap-year shift rules out A.** Day-of-year does not line calendar dates up across years:
> Oct 15 is day **288** in a normal year but **289** in a leap year (Feb 29 pushes everything
> after it by one). So a `day288` column holds Oct 15 in normal years and Oct 14 in leap years,
> and "Oct 15 across years" would silently mix them — you'd have to compute the day-of-year of
> Oct 15 *per year* and pick a different column for leap years. B and C key by the calendar date
> itself, so the comparison is exact.
>
> **B over C** because C's only edge is row count (~3M vs ~36M), and 36M narrow rows is nothing
> for Postgres — not worth a 366-column table that's miserable to define, review and migrate.
> 31 columns is the nicer engineering choice. `mon` goes in the PK and the `WHERE`/join, exactly
> like `yr`.

### Why not go wider still (one row per year / per month)

A recurring suggestion is to collapse rows further: for daily, one row **per year** with 366
calendar-named columns (`jan01…dec31`, `feb29` always 0 except leap years); for hourly, one
row **per month** with `24 × 31 = 744` columns. The stated goal is "fewer rows." We don't do
this, for one root reason: **row count is not a cost driver here, and width is.**

Postgres doesn't care about 3M vs 36M rows — it runs fine into the billions, and anything that
would strain row count (partitioning, columnar) we'd reach for regardless. What actually costs
on these tables — and all three get *worse* as the row gets wider — is:

1. **Per-click write amplification (the decisive one).** MVCC rewrites the *entire row* on every
   `UPDATE` and leaves the old version as a dead tuple to vacuum. This is the busiest write path
   in the product (every redirect). So row width ≈ cost per click. B's hourly row is 24 columns
   (~100 B); a 744-column monthly row is ~3 KB → **~30× the write amplification and dead-tuple
   churn on the hottest write**, to save a row count that didn't need saving.
2. **Hot-row contention.** One row per (key, period) is a lock hotspot for concurrent clicks; the
   wider the period a row covers, the longer it stays hot. A month-wide hourly row is a month-long
   hotspot per popular URL.
3. **Sparse-storage waste (long tail).** Clicks are power-law — most URLs are low-traffic. A fat
   row materializes its full width on the *first* click: a URL clicked once pays for a 366-column
   (~1.5 KB) yearly row under the daily "per-year" idea vs a single 31-column (~120 B) row under
   B. The row-count "saving" is eaten by width — you only save ~23 B of tuple header per collapsed
   row.

The daily "per-year" variant is exactly **Option C** above — *statistically correct* (calendar
columns align across years), just not worth the 366-column table for a non-benefit. The hourly
"per-month" variant is worse than non-benefit: it's an active regression on the hot path. B is
already the wide-table design the suggestion is reaching for — wide enough that a day of hourly /
a month of daily for one URL is a single row with an O(1) limit lookup, but deliberately **not so
wide that the per-click rewrite and the hotspot blow up.** If single-URL full-range *reads* ever
become a concern, the answer is a read-side rollup (e.g. the optional `day_total` column under
Open decisions) or a cache — never a wider write table.

## Write path (`stats.Process`)

The day/hour receivers can't use a blind `UPDATE` — the row for today / this-month may not
exist yet (rows are created lazily on the period's first click; you can't pre-seed every
future date). They use an **UPDATE-first upsert** via a data-modifying CTE, so the common
path is a cheap in-place `UPDATE` of an unindexed counter column and only the *first* click of
a period falls through to the `INSERT`:

```sql
-- hourly
WITH up AS (
  UPDATE hourly_count SET hour14 = hour14 + 1
  WHERE key = $1 AND bucket_date = '2026-10-15'
  RETURNING 1
)
INSERT INTO hourly_count (key, bucket_date, hour14)
SELECT $1, '2026-10-15', 1 WHERE NOT EXISTS (SELECT 1 FROM up)
ON CONFLICT (key, bucket_date) DO UPDATE SET hour14 = hourly_count.hour14 + 1;

-- daily (same shape, keyed by yr+mon)
```

Why UPDATE-first rather than a plain `INSERT … ON CONFLICT`: `ON CONFLICT` uses *speculative
insertion* — it inserts a tentative heap+index tuple, detects the conflict, kills it, then
updates — which churns the index and leaves a dead tuple on **every** click. The CTE's
common path is just the HOT `UPDATE` (no index touch, since counter columns aren't indexed);
the `INSERT` only runs on the period's first click, where `ON CONFLICT` still covers the
concurrent-first-click race. A micro-optimization, but this is the busiest write path in the
product and it's a drop-in single statement. The dynamic column name is injected with
`fmt.Sprintf` as before.

`total_count` keeps its blind `UPDATE … SET total = total + 1` (its row is seeded on create).
`CreateShortURL` seeds **only** `total_count` / `useragent_count` / `country_count`; the
hourly/daily rows appear on first click.

> **Portability:** both the data-modifying CTE and `ON CONFLICT` are Postgres-specific. The
> app is already Postgres-only (pgx, pgxpool, JSONB, `ON CONFLICT`, wide-column tables), so
> this adds no new constraint; genuine cross-DB support would need a query-abstraction layer,
> not avoiding this one feature.

## Redirect limit query (`RetrieveValidSQL`)

Today it `INNER JOIN`s the counter tables (safe only because every row is pre-seeded). With
lazy rows it must become **`LEFT JOIN … COALESCE(…, 0)`**, scoped to the current period:

```sql
SELECT
  u.key, …,
  u.total_limit  - COALESCE(t.total, 0)       AS total_left,
  u.daily_limit  - COALESCE(d.%[1]s, 0)        AS daily_left,   -- %[1]s = d{today's day-of-month}
  u.hourly_limit - COALESCE(h.%[2]s, 0)        AS hourly_left,  -- %[2]s = hour{now}
  …
FROM shorturl u
LEFT JOIN total_count  t ON t.key = u.key
LEFT JOIN daily_count  d ON d.key = u.key AND d.yr = %[3]s AND d.mon = %[4]s
LEFT JOIN hourly_count h ON h.key = u.key AND h.bucket_date = '%[5]s'
WHERE u.key = $1 AND u.status = 'active' AND now() BETWEEN u.valid_from AND u.valid_until
```

The redirect injects the current period (UTC) as the `fmt.Sprintf` args `%[3]s`/`%[4]s`/`%[5]s`
(year / month / `YYYY-MM-DD`). The period predicates (`d.yr/d.mon = …`, `h.bucket_date = …`)
are what make the limit
"per current period" — a stale row from another day/year simply isn't joined, so its count
reads as 0.

> **Timezone:** keep using **UTC** for `bucket_date` / hour / year, matching the existing
> fix (`time.Now().UTC()` in `stats.Process` and the redirect) so the increment and the
> limit check always address the same column. `CURRENT_DATE` / `now()` in SQL must agree —
> set the DB session to UTC (or compute the date/hour in Go and pass them as parameters, as
> the redirect already does for the column names).

## Retention & partitioning

This is the only genuinely new machinery.

- **`hourly_count`** is the big one. `PARTITION BY RANGE (bucket_date)`, one partition per
  month. Pruning old data is then `DROP … PARTITION` (instant, no `DELETE`/vacuum). Pick a
  window (e.g. keep 6–12 months of hourly detail).
- **`daily_count`** is small (one row per key per year). Keep for several years; partition by
  `yr` only if it ever warrants it.
- **`total_count`** is tiny; keep forever.
- A simple scheduled job drops hourly partitions past the retention window. That job is the
  one background process to get right.

At serious scale (billions of hourly rows) the usual next step is a columnar/analytics store
(ClickHouse / TimescaleDB / Tinybird) — Postgres with partitioning carries a long way first,
so it's not an MVP concern, just a known ceiling.

## Migration

The old tables can't be mapped cleanly to dated rows (the historical data has no
date/year), and some of it is semantically wrong (accumulated across periods). Since this is
pre-MVP:

- **Recommended:** redefine the three tables with the new schema (drop + recreate), starting
  counts fresh from the cutover. Low-value, partly-wrong history is discarded.
- If any history must be preserved: keep the old tables read-only for legacy stats until
  they age out, and start the new tables empty from the cutover date.

Files to touch when implementing: `shared/db/create.sql`, a new migration, the
`stats.Process` receivers and seed SQLs, `shorturl.CreateShortURL` seeding (total only),
`shorturl.RetrieveValidSQL`, and the read side `stats.Retrieve` (+ the stats endpoint
shape, which currently returns `byDay`/`byHour` maps — those now come from the dated rows).

## What the API/graphs get

Each chart reads the right granularity directly — no runtime aggregation:

| View | Source |
|---|---|
| headline total | `total_count.total` |
| clicks per hour, recent | `hourly_count` rows over a date range |
| clicks per day, this year / multi-year | `daily_count` |
| "2 pm across days" | `hourly_count.hour14` across `bucket_date` |
| "Oct 15 across years" | `daily_count.d15` where `mon=10`, across `yr` |

## Status

**Implemented** (branch `design/stats-counters`): schema (`create.sql` + migration 0005),
`stats.Process` upserts, `shorturl.RetrieveValidSQL` + both redirect handlers, `stats.Retrieve`
read side, and tests (including `TestLimitIsolatedPerPeriod` — a counter maxed in a different
period must not block the current one). The one piece **not** built yet is the
**retention/partition job** for `hourly_count` (below) — do it before the table grows large.

## Open decisions

- Hourly retention window (6 vs 12 months?) and when to add monthly partitioning + the
  drop-old-partitions job.
- Optionally add a `day_total` column to `daily_count` for a single-column daily total.

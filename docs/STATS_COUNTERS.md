# Click counters — time-bucketed redesign (design)

Status: **design, not yet implemented.** Captures the decision from the Dec 2026
discussion so it's ready to build.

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

### `daily_count` — add `yr` to the PK, label columns by calendar month-day

```
daily_count(
  key TEXT,
  yr  INT,                     -- the year (NEW, part of PK)
  md0101 INT, … md1231 INT,    -- 366 valid calendar month-days
  PRIMARY KEY (key, yr)
)
```
- **Write:** upsert the `(key, thisYear)` row, `md{MM}{DD} += 1`.
- **Daily limit:** read `md{today}` from `(key, thisYear)`. (Optionally also keep a
  `day_total` column so the daily-limit read is a single column, not a 366-way reference.)
- **"Oct 15 across years":** `SELECT yr, md1015 FROM daily_count WHERE key = $1 ORDER BY yr`.
- **Size:** at most **one row per key per active year** (~3M rows for 1M keys over 3 years).
- Retained **years**.

> **Why month-day columns, not day-of-year.** Day-of-year does **not** line up calendar
> dates across years: Oct 15 is day **288** in a normal year but day **289** in a leap year
> (Feb 29 shifts everything after it). So a `day288` column would mix Oct 15 and Oct 14, and
> "Oct 15 across years" would be wrong. Keying the columns by **calendar month-day**
> (`md0101…md1231`, 366 valid combinations — same column count as today) makes the
> comparison exact. If you prefer literal day-of-year, it still works for *limits*, but
> cross-year calendar comparisons then need leap-year handling in the query.

## Write path (`stats.Process`)

The day/hour receivers change from blind `UPDATE` to an **upsert**, because the row for
today / this-year may not exist yet (rows are created lazily on first click of the period —
you can't pre-seed every future date):

```sql
-- hourly
INSERT INTO hourly_count (key, bucket_date, hour14) VALUES ($1, CURRENT_DATE, 1)
ON CONFLICT (key, bucket_date) DO UPDATE SET hour14 = hourly_count.hour14 + 1;

-- daily
INSERT INTO daily_count (key, yr, md1015) VALUES ($1, EXTRACT(YEAR FROM now())::int, 1)
ON CONFLICT (key, yr) DO UPDATE SET md1015 = daily_count.md1015 + 1;
```

The dynamic column name (`hour14`, `md1015`) is injected with `fmt.Sprintf` exactly as the
current receivers already do. `total_count` keeps its blind `UPDATE … SET total = total + 1`
(its row is seeded on create). `CreateShortURL` seeds **only** `total_count` now — the
hourly/daily rows appear on first click.

## Redirect limit query (`RetrieveValidSQL`)

Today it `INNER JOIN`s the counter tables (safe only because every row is pre-seeded). With
lazy rows it must become **`LEFT JOIN … COALESCE(…, 0)`**, scoped to the current period:

```sql
SELECT
  u.key, …,
  u.total_limit  - COALESCE(t.total, 0)       AS total_left,
  u.daily_limit  - COALESCE(d.%[1]s, 0)        AS daily_left,   -- %[1]s = md{today}
  u.hourly_limit - COALESCE(h.%[2]s, 0)        AS hourly_left,  -- %[2]s = hour{now}
  …
FROM shorturl u
LEFT JOIN total_count  t ON t.key = u.key
LEFT JOIN daily_count  d ON d.key = u.key AND d.yr = EXTRACT(YEAR FROM now())::int
LEFT JOIN hourly_count h ON h.key = u.key AND h.bucket_date = CURRENT_DATE
WHERE u.key = $1 AND u.status = 'active' AND now() BETWEEN u.valid_from AND u.valid_until
```

The period predicates (`d.yr = …`, `h.bucket_date = CURRENT_DATE`) are what make the limit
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
| "Oct 15 across years" | `daily_count.md1015` across `yr` |

## Open decisions

- Hourly retention window (6 vs 12 months?).
- Keep a `day_total` column in `daily_count` for a one-column daily-limit read?
- Confirm month-day columns (recommended) vs literal day-of-year for `daily_count`.

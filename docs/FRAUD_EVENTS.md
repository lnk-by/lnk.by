# Fraud trend: one raw row per flagged attempt

The superadmin's "Flagged URL attempts" chart (Analytics in the "All organizations" scope, and the
moderation page) shows how many URL-creation attempts screening refused per day. Since migration 0061 it is
aggregated on read from `blocked_event`, the same design as clicks (`click_event`, docs/CLICK_EVENTS.md)
and the audit log (docs/AUDIT.md): raw append-only rows, counted when read.

## Why not `blocked_attempt` or `fraud_daily`

* `blocked_attempt` is the moderation log: one row per (kind, normalized value) with an `attempts` counter,
  so a superadmin reviews a URL once however often it was tried. It can't say *when* the attempts happened.
* `fraud_daily` (migrations 0027/0028, dropped by 0061) was a row per month with a column per day, bumped
  in place: UTC days only, no breakdown, 31-column SQL, and a hot row every attempt updated.

## The table

```
blocked_event (ts, kind, detector, reason, org_id, customer_id, attempt_id, n)  -- index on ts
```

| Column | Meaning |
|---|---|
| `ts` | when the attempt was refused |
| `kind` | `target` (a phishing/malware URL) or `shortcode` (a brand-reserved short code), as `blocked_attempt` |
| `detector` | `heuristic` (lookalike/typosquat), `webrisk` (Google Web Risk), `scheme` (a `javascript:`, `data:`, `file:`… target), `parse` (not a valid URL; only before typos stopped counting, see below), `reservation` (reserved short code); `''` = not recorded (history copied from `fraud_daily`) |
| `reason` | the user-facing reason, at most 255 characters |
| `org_id`, `customer_id` | the submitter's organization and account; NULL = anonymous "quick shorten". `ON DELETE SET NULL`: deleting an org or an account keeps the platform's count |
| `attempt_id` | the attempt's row in `blocked_attempt` (`ON DELETE SET NULL`) |
| `n` | attempts the row stands for: 1, or a whole day's count for the history copied from `fraud_daily` |

**Writing.** `blocked.Record` inserts the `blocked_attempt` upsert and the event in one statement (a
data-modifying CTE), so the two never disagree. Best-effort as before: a failure never changes the response
the user gets. A value a superadmin overrode (`allowed`) is let through and adds no event.

**What counts.** A target that isn't a web page is sorted first (`shorturl.targetKind`). A script or
local-content scheme (`javascript:`, `vbscript:`, `data:`, `file:`, `blob:`…) is never a typo, so it is
flagged (`scheme`) and counts towards the auto-block like a phishing URL. Anything else that isn't an
`http(s)` URL with a host (no `https://`, `mailto:`, plain text) is a mistake: a validation error (400), not
logged, not counted, so a user who mistypes a few times isn't auto-blocked. So is a host the public internet
can't reach (`http://xxx`, `localhost`, `*.local`, `*.internal`, a private IP) and a last label that can't be a
top-level domain (`example.123`). The `url.internal_targets` setting (env `URL_INTERNAL_TARGETS`, off) allows
the internal ones, for a server inside a company network; they then skip the screening, which judges
public-internet links only. Whether a domain exists is not checked. Every flagged attempt, anonymous included, of both kinds. `fraud_daily` counted only
targets; a reserved short code that a stranger tries to register is an impersonation attempt too, and the
detector breakdown shows it apart (`reservation`), so it now counts. Totals from before 0061 are targets only.

**A plain table, not partitioned.** `click_event` is partitioned by month because it holds millions of rows
and drops a month with `DROP` instead of a `DELETE` (docs/CLICK_EVENTS.md, "Retention"). Flagged attempts
are orders of magnitude fewer, so a plain table with an index on `ts` and a daily `DELETE` is the simplest
correct thing, and it can keep real foreign keys (`click_event` can't: a partitioned table's rows are moved
and deleted by triggers instead). Partition it if it ever reaches millions of rows a month.

**Retention.** Rows older than 400 days (`blocked.EventRetentionDays`) are deleted by the click job (the
standalone server's `STATS_PURGE_INTERVAL` loop, or the `aws/stats/retention` lambda): the chart reads up to
a year, plus a month of slack, as the audit log's default of 13 months. Nothing is archived: the moderation
log (`blocked_attempt`) and the audit log (`link.flagged`) keep the details.

## Reading

`GET /admin/fraud-trend` (superadmin only):

| Parameter | Default | Meaning |
|---|---|---|
| `days` | 30 | the last N days ending today, 1..366 |
| `tz` | `UTC` | IANA time zone the days are counted in; the web sends the viewer's, as the rest of Analytics |
| `by` | none | `detector` or `kind`: each day also carries `by: {value: count}` |

The answer is a day per row, oldest first, zero-filled: `[{date, count, by?}]`. The query is
`SELECT to_char(ts AT TIME ZONE $tz, 'YYYY-MM-DD'), <by>, sum(n) … WHERE ts >= <the window's first local
midnight> GROUP BY 1, 2`.

## The chart

`web/src/components/TrendChart.tsx` asks for a year by detector in the viewer's zone and draws the picked
window (7d / 30d / 90d presets or a custom range) with the analytics `SeriesChart`: a line per detector, the
busiest first in the fixed categorical colour order, a legend for two or more, the rest summed into a grey
dashed "Other" when there are more than five (`web/src/lib/fraudTrend.ts`). The Table button shows the values.

## Migration 0061

Creates `blocked_event`, copies `fraud_daily` (one row per non-zero day: `ts` = that day 00:00 UTC, `n` = the
count, kind `target`, detector `''`, reason `backfill`) and drops `fraud_daily`, in one transaction. The copy
runs only while `fraud_daily` exists, so running it again changes nothing (`TestMigration0061` runs it twice).

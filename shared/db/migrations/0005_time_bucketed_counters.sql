-- Migration 0005 — time-bucketed click counters.
--
-- daily_count/hourly_count were keyed by short-URL key only, so hour-of-day / day-of-year
-- buckets accumulated forever and were reused across periods — breaking the per-hour limit
-- (after day 1) and the per-day limit (after ~1 year). This puts the period in the key:
--   hourly_count  keyed (key, bucket_date)  — 24 hour columns, one row per key per day
--   daily_count   keyed (key, yr, mon)      — 31 day-of-month columns, one row per key per month
-- total_count is unchanged. See docs/STATS_COUNTERS.md.
--
-- The old accumulated data can't be mapped to dated rows (and is partly wrong), so this drops
-- and recreates the two tables — counts start fresh from the cutover.
--
--   psql "$DB_URL" -f shared/db/migrations/0005_time_bucketed_counters.sql

BEGIN;

DROP TABLE IF EXISTS daily_count;
DROP TABLE IF EXISTS hourly_count;

CREATE TABLE daily_count (
	key VARCHAR(32) NOT NULL,
	yr INT NOT NULL,
	mon INT NOT NULL,
	d01 INT NOT NULL DEFAULT 0, d02 INT NOT NULL DEFAULT 0, d03 INT NOT NULL DEFAULT 0,
	d04 INT NOT NULL DEFAULT 0, d05 INT NOT NULL DEFAULT 0, d06 INT NOT NULL DEFAULT 0,
	d07 INT NOT NULL DEFAULT 0, d08 INT NOT NULL DEFAULT 0, d09 INT NOT NULL DEFAULT 0,
	d10 INT NOT NULL DEFAULT 0, d11 INT NOT NULL DEFAULT 0, d12 INT NOT NULL DEFAULT 0,
	d13 INT NOT NULL DEFAULT 0, d14 INT NOT NULL DEFAULT 0, d15 INT NOT NULL DEFAULT 0,
	d16 INT NOT NULL DEFAULT 0, d17 INT NOT NULL DEFAULT 0, d18 INT NOT NULL DEFAULT 0,
	d19 INT NOT NULL DEFAULT 0, d20 INT NOT NULL DEFAULT 0, d21 INT NOT NULL DEFAULT 0,
	d22 INT NOT NULL DEFAULT 0, d23 INT NOT NULL DEFAULT 0, d24 INT NOT NULL DEFAULT 0,
	d25 INT NOT NULL DEFAULT 0, d26 INT NOT NULL DEFAULT 0, d27 INT NOT NULL DEFAULT 0,
	d28 INT NOT NULL DEFAULT 0, d29 INT NOT NULL DEFAULT 0, d30 INT NOT NULL DEFAULT 0,
	d31 INT NOT NULL DEFAULT 0,
	PRIMARY KEY (key, yr, mon)
);

CREATE TABLE hourly_count (
	key VARCHAR(32) NOT NULL,
	bucket_date DATE NOT NULL,
	hour00 INT NOT NULL DEFAULT 0, hour01 INT NOT NULL DEFAULT 0, hour02 INT NOT NULL DEFAULT 0,
	hour03 INT NOT NULL DEFAULT 0, hour04 INT NOT NULL DEFAULT 0, hour05 INT NOT NULL DEFAULT 0,
	hour06 INT NOT NULL DEFAULT 0, hour07 INT NOT NULL DEFAULT 0, hour08 INT NOT NULL DEFAULT 0,
	hour09 INT NOT NULL DEFAULT 0, hour10 INT NOT NULL DEFAULT 0, hour11 INT NOT NULL DEFAULT 0,
	hour12 INT NOT NULL DEFAULT 0, hour13 INT NOT NULL DEFAULT 0, hour14 INT NOT NULL DEFAULT 0,
	hour15 INT NOT NULL DEFAULT 0, hour16 INT NOT NULL DEFAULT 0, hour17 INT NOT NULL DEFAULT 0,
	hour18 INT NOT NULL DEFAULT 0, hour19 INT NOT NULL DEFAULT 0, hour20 INT NOT NULL DEFAULT 0,
	hour21 INT NOT NULL DEFAULT 0, hour22 INT NOT NULL DEFAULT 0, hour23 INT NOT NULL DEFAULT 0,
	PRIMARY KEY (key, bucket_date)
);

COMMIT;

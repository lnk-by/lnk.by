DROP TABLE IF EXISTS click_hourly;
CREATE TABLE click_hourly (
  short_url_id uuid NOT NULL, hour timestamptz NOT NULL, org_id uuid NOT NULL, clicks int NOT NULL,
  PRIMARY KEY (short_url_id, hour));
CREATE INDEX click_hourly_org_hour ON click_hourly (org_id, hour);
\timing on
-- one closed month (last full month) - the operation a nightly/monthly job would do
INSERT INTO click_hourly
SELECT short_url_id, date_trunc('hour', ts), org_id, count(*)
FROM click_event WHERE ts >= date_trunc('month', now()) - interval '1 month' AND ts < date_trunc('month', now())
GROUP BY 1, 2, 3;
-- one closed day (yesterday) - the incremental job
DELETE FROM click_hourly WHERE hour >= date_trunc('day', now()) - interval '1 day' AND hour < date_trunc('day', now());
INSERT INTO click_hourly
SELECT short_url_id, date_trunc('hour', ts), org_id, count(*)
FROM click_event WHERE ts >= date_trunc('day', now()) - interval '1 day' AND ts < date_trunc('day', now())
GROUP BY 1, 2, 3;
-- rest of history up to the start of today
INSERT INTO click_hourly
SELECT short_url_id, date_trunc('hour', ts), org_id, count(*)
FROM click_event WHERE (ts < date_trunc('month', now()) - interval '1 month') OR (ts >= date_trunc('month', now()) AND ts < date_trunc('day', now()) - interval '1 day')
GROUP BY 1, 2, 3;
\timing off
VACUUM ANALYZE click_hourly;
SELECT count(*) rollup_rows, pg_size_pretty(pg_total_relation_size('click_hourly')) rollup_size FROM click_hourly;

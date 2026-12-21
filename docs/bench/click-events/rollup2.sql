-- variant: covering indexes on the hourly rollup (index-only scans), and a daily rollup
\timing on
CREATE INDEX IF NOT EXISTS click_hourly_link_cov ON click_hourly (short_url_id, hour) INCLUDE (clicks);
CREATE INDEX IF NOT EXISTS click_hourly_org_cov  ON click_hourly (org_id, hour) INCLUDE (clicks);
DROP INDEX IF EXISTS click_hourly_org_hour;
DROP TABLE IF EXISTS click_daily;
CREATE TABLE click_daily (short_url_id uuid NOT NULL, day date NOT NULL, org_id uuid NOT NULL, clicks int NOT NULL,
  PRIMARY KEY (short_url_id, day) INCLUDE (clicks));
CREATE INDEX click_daily_org_cov ON click_daily (org_id, day) INCLUDE (clicks);
-- one closed month into the daily rollup, from the hourly rollup (cheap) and from raw
INSERT INTO click_daily SELECT short_url_id, (ts AT TIME ZONE 'UTC')::date, org_id, count(*)
FROM click_event WHERE ts >= date_trunc('month', now()) - interval '1 month' AND ts < date_trunc('month', now()) GROUP BY 1,2,3;
TRUNCATE click_daily; INSERT INTO click_daily SELECT short_url_id, (hour AT TIME ZONE 'UTC')::date, org_id, sum(clicks)
FROM click_hourly GROUP BY 1,2,3;
\timing off
VACUUM ANALYZE click_hourly; VACUUM ANALYZE click_daily;
SELECT 'hourly' t, count(*) rows_, pg_size_pretty(pg_total_relation_size('click_hourly')) size FROM click_hourly
UNION ALL SELECT 'daily', count(*), pg_size_pretty(pg_total_relation_size('click_daily')) FROM click_daily;

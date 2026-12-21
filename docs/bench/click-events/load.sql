-- usage: psql -v per_day=25316 -f load.sql   (395 days, rows appended in ts order like real traffic)
DROP INDEX IF EXISTS click_event_link_ts, click_event_org_ts, click_event_ts_brin;
TRUNCATE click_event;
SET work_mem = '64MB';  -- loader only
SET bench.per_day = :per_day;
DO $$
DECLARE d int; n int := current_setting('bench.per_day')::int; t0 timestamptz := now();
BEGIN
  FOR d IN REVERSE 394..0 LOOP
    INSERT INTO click_event
    SELECT g.ts, sl.id, sl.org_id, g.qr_ref, g.country, g.referrer_host, g.device, g.ip_hash, g.visitor_id
    FROM (
      SELECT t0 - (d + random()) * interval '1 day' AS ts,
             floor(random()*1000000)::int AS s,
             CASE WHEN random() < 0.15 THEN floor(random()*5)::smallint END AS qr_ref,
             (ARRAY['US','DE','GB','FR','IN','BR','IL','CA','JP','NL','ES','IT','PL','UA','AU','MX','SE','TR','KR','AR'])[1+floor(power(random(),2)*20)::int] AS country,
             (ARRAY[NULL,'google.com','t.co','facebook.com','linkedin.com','instagram.com','reddit.com','youtube.com','news.ycombinator.com','bing.com'])[1+floor(power(random(),1.5)*10)::int] AS referrer_host,
             floor(random()*4)::smallint AS device,
             decode(lpad(to_hex(floor(random()*3000000)::bigint),16,'0'),'hex') AS ip_hash,
             decode(lpad(to_hex(floor(random()*2000000)::bigint),16,'0'),'hex') AS visitor_id
      FROM generate_series(1, n)
    ) g JOIN slot sl ON sl.s = g.s
    ORDER BY g.ts;
    COMMIT;
  END LOOP;
END $$;
\timing on
CREATE INDEX click_event_link_ts ON click_event (short_url_id, ts);
CREATE INDEX click_event_org_ts  ON click_event (org_id, ts);
CREATE INDEX click_event_ts_brin ON click_event USING brin (ts);
VACUUM (ANALYZE) click_event;
\timing off
SELECT count(*) AS rows FROM click_event;
SELECT pg_size_pretty(sum(pg_table_size(c.oid))) heap, pg_size_pretty(sum(pg_indexes_size(c.oid))) idx,
       pg_size_pretty(sum(pg_total_relation_size(c.oid))) total,
       round(sum(pg_table_size(c.oid))::numeric/(select count(*) from click_event),1) heap_b_per_row,
       round(sum(pg_indexes_size(c.oid))::numeric/(select count(*) from click_event),1) idx_b_per_row
FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid WHERE i.inhparent='click_event'::regclass;
SELECT c.relname, pg_size_pretty(sum(pg_relation_size(x.indexrelid))) FROM pg_inherits i JOIN pg_index x ON x.indrelid=i.inhrelid JOIN pg_class c ON c.oid=x.indexrelid WHERE i.inhparent='click_event'::regclass GROUP BY 1 ORDER BY 1 LIMIT 0;
SELECT split_part(ic.relname,'_',4) idx, pg_size_pretty(sum(pg_relation_size(ic.oid))) FROM pg_inherits i JOIN pg_index x ON x.indrelid=i.inhrelid JOIN pg_class ic ON ic.oid=x.indexrelid WHERE i.inhparent='click_event'::regclass GROUP BY 1;

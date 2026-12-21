-- links: 5000 links, Zipf(1) popularity by rank, ~200 orgs; org 1 (big) ~30% of clicks
DROP TABLE IF EXISTS link, slot CASCADE;
CREATE TABLE link AS
SELECT r AS rank, md5('l'||r)::uuid AS id, 'k'||r AS key,
       md5('o'||CASE WHEN r IN (2,3) OR r % 4 = 0 THEN 1 ELSE 2 + (r*7919) % 199 END)::uuid AS org_id,
       CASE WHEN r IN (2,3) OR r % 4 = 0 THEN 1 ELSE 2 + (r*7919) % 199 END AS org_no,
       1.0/r AS w
FROM generate_series(1,5000) r;
-- 1M slots, each link gets slots proportional to weight (sampling table for generate_series)
CREATE TABLE slot AS
WITH c AS (SELECT rank, id, org_id,
                  floor(coalesce(sum(w) OVER (ORDER BY rank ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING),0) / sum(w) OVER () * 1000000)::int AS lo,
                  floor(sum(w) OVER (ORDER BY rank) / sum(w) OVER () * 1000000)::int AS hi FROM link)
SELECT s, c.id, c.org_id FROM c, generate_series(c.lo, c.hi - 1) s;
ALTER TABLE slot ADD PRIMARY KEY (s);
ANALYZE link; ANALYZE slot;

DROP TABLE IF EXISTS click_event CASCADE;
CREATE TABLE click_event (
  ts            timestamptz NOT NULL,
  short_url_id  uuid        NOT NULL,
  org_id        uuid        NOT NULL,
  qr_ref        smallint,
  country       char(2),
  referrer_host text,
  device        smallint,
  ip_hash       bytea,
  visitor_id    bytea
) PARTITION BY RANGE (ts);
DO $$
DECLARE m date := date_trunc('month', now() - interval '13 months')::date;
BEGIN
  WHILE m <= date_trunc('month', now() + interval '1 month')::date LOOP
    EXECUTE format('CREATE TABLE click_event_%s PARTITION OF click_event FOR VALUES FROM (%L) TO (%L)',
                   to_char(m,'YYYYMM'), m, (m + interval '1 month')::date);
    m := (m + interval '1 month')::date;
  END LOOP;
END $$;

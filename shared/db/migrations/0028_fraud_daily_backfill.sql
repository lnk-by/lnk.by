-- 0028_fraud_daily_backfill: one-time seed of fraud_daily from the existing blocked_attempt log, so
-- the superadmin trend chart shows flagged attempts that predate the per-event counter (which only
-- started at the 0027 deploy). Rebuilds the table (TRUNCATE + INSERT) so attempts already counted
-- live are not double-counted. Each logged URL's total 'attempts' is placed on its last-seen
-- (updated_at) UTC day — approximate, since the dedup log keeps no per-event timestamps. Only 'target'
-- (phishing/abuse) rows count; 'shortcode' reservations are not fraud.
--
--   psql "$DB_URL" -f shared/db/migrations/0028_fraud_daily_backfill.sql

BEGIN;

TRUNCATE fraud_daily;

INSERT INTO fraud_daily (yr, mon,
  d01, d02, d03, d04, d05, d06, d07, d08, d09, d10, d11, d12, d13, d14, d15, d16, d17, d18, d19, d20, d21, d22, d23, d24, d25, d26, d27, d28, d29, d30, d31)
SELECT EXTRACT(year  FROM updated_at AT TIME ZONE 'UTC')::int AS yr,
       EXTRACT(month FROM updated_at AT TIME ZONE 'UTC')::int AS mon,
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=1), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=2), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=3), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=4), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=5), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=6), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=7), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=8), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=9), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=10), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=11), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=12), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=13), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=14), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=15), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=16), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=17), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=18), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=19), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=20), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=21), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=22), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=23), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=24), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=25), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=26), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=27), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=28), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=29), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=30), 0),
       COALESCE(SUM(attempts) FILTER (WHERE EXTRACT(day FROM updated_at AT TIME ZONE 'UTC')=31), 0)
FROM blocked_attempt
WHERE kind = 'target'
GROUP BY 1, 2;

COMMIT;

-- 0061_blocked_events: the fraud trend from raw events (docs/FRAUD_EVENTS.md).
--
-- blocked_event: one row per flagged URL-creation attempt (a phishing/malware target, or a brand-reserved
--                short code), written with its blocked_attempt row; the superadmin fraud-trend chart is
--                aggregated from it on read, in the viewer's time zone and by detector/kind (as click_event
--                and audit_log). Replaces fraud_daily (0027/0028: a row per month with a column per day,
--                bumped in place, UTC days only, no breakdown).
--
-- fraud_daily's history is copied as one row per non-zero day (ts = that day 00:00 UTC, n = the day's count,
-- kind 'target', detector '' = not recorded, reason 'backfill'), then fraud_daily is dropped, in one
-- transaction.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0061_blocked_events.sql
--
-- Safe to re-run: the copy runs only while fraud_daily exists, and drops it.

BEGIN;

CREATE TABLE IF NOT EXISTS blocked_event (
	ts          TIMESTAMPTZ  NOT NULL DEFAULT now(),
	kind        VARCHAR(16)  NOT NULL CHECK (kind IN ('target', 'shortcode')),
	detector    VARCHAR(32)  NOT NULL DEFAULT '',
	reason      VARCHAR(255) NOT NULL DEFAULT '',
	org_id      UUID REFERENCES organization(id) ON DELETE SET NULL,
	customer_id UUID REFERENCES customer(id) ON DELETE SET NULL,
	attempt_id  UUID REFERENCES blocked_attempt(id) ON DELETE SET NULL,
	n           INT          NOT NULL DEFAULT 1 CHECK (n > 0)
);
CREATE INDEX IF NOT EXISTS idx_blocked_event_ts ON blocked_event (ts);

DO $$
BEGIN
	IF to_regclass('fraud_daily') IS NOT NULL THEN
		INSERT INTO blocked_event (ts, kind, detector, reason, n)
		SELECT make_date(f.yr, f.mon, d.day)::timestamp AT TIME ZONE 'UTC', 'target', '', 'backfill', d.n
		FROM fraud_daily f
		CROSS JOIN LATERAL (VALUES
			(1, f.d01), (2, f.d02), (3, f.d03), (4, f.d04), (5, f.d05), (6, f.d06), (7, f.d07), (8, f.d08),
			(9, f.d09), (10, f.d10), (11, f.d11), (12, f.d12), (13, f.d13), (14, f.d14), (15, f.d15), (16, f.d16),
			(17, f.d17), (18, f.d18), (19, f.d19), (20, f.d20), (21, f.d21), (22, f.d22), (23, f.d23), (24, f.d24),
			(25, f.d25), (26, f.d26), (27, f.d27), (28, f.d28), (29, f.d29), (30, f.d30), (31, f.d31)
		) AS d(day, n)
		WHERE d.n > 0;
		DROP TABLE fraud_daily;
	END IF;
END $$;

COMMIT;

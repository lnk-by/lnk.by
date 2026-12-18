-- 0027_fraud_daily: a platform-wide daily count of flagged (phishing/abuse) URL submissions, so the
-- superadmin can see whether fraud attempts are trending up. Same shape as daily_count but global —
-- one row per (year, month), one column per day-of-month. Counts EVERY flagged attempt, including
-- anonymous "quick shorten" (the biggest vector).
--
--   psql "$DB_URL" -f shared/db/migrations/0027_fraud_daily.sql

BEGIN;

CREATE TABLE IF NOT EXISTS fraud_daily (
	yr  INT NOT NULL,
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
	PRIMARY KEY (yr, mon)
);

COMMIT;

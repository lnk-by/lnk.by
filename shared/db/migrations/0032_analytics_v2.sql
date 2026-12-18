-- 0032_analytics_v2: per-day click breakdowns (referrer, country, device, os, browser, QR vs link, QR ref,
-- ?ref=, UTM), a bot-only hourly counter so stats can leave bots out, several QR codes per short link, and
-- two plan limits (QR codes per link, days of stats history). Design: docs/ANALYTICS.md.
--
--   psql "$DB_URL" -f shared/db/migrations/0032_analytics_v2.sql
--
-- Safe to re-run. Click limits are unaffected: total/daily/hourly_count keep counting every click.

BEGIN;

-- One narrow row per link, UTC day, dimension and value; written for human clicks only.
CREATE TABLE IF NOT EXISTS click_dim_daily (
	key    VARCHAR(32)  NOT NULL,
	day    DATE         NOT NULL,
	dim    VARCHAR(16)  NOT NULL,
	value  VARCHAR(128) NOT NULL,
	clicks INT          NOT NULL DEFAULT 0,
	PRIMARY KEY (key, day, dim, value)
);
CREATE INDEX IF NOT EXISTS idx_click_dim_daily_day ON click_dim_daily (day);

-- Same shape as hourly_count, but only bot clicks: human = hourly_count - bot_hourly_count.
CREATE TABLE IF NOT EXISTS bot_hourly_count (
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

-- Several QR codes per short link. Each encodes <short url>?qr=<ref>, so scans are told apart.
CREATE TABLE IF NOT EXISTS qr_code (
	id         UUID PRIMARY KEY,
	key        VARCHAR(32)  NOT NULL REFERENCES shorturl(key) ON DELETE CASCADE,
	ref        VARCHAR(32)  NOT NULL,             -- [a-z0-9-], unique per link
	name       VARCHAR(128) NOT NULL DEFAULT '',
	config     JSONB        NOT NULL DEFAULT '{}', -- visual design, as shorturl_qr.config
	created_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
	UNIQUE (key, ref)
);
-- The old single design per link becomes that link's first QR code (ref 'qr').
INSERT INTO qr_code (id, key, ref, name, config, updated_at)
	SELECT gen_random_uuid(), q.key, 'qr', 'QR code', q.config, q.updated_at FROM shorturl_qr q
	ON CONFLICT (key, ref) DO NOTHING;

-- Plan limits (NULL = inherit). Placeholder numbers, to be reviewed with pricing.
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_qr_codes_per_link INT;  -- -1 = unlimited
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS stats_history_days    INT;  -- -1 = unlimited
UPDATE entitlement SET max_qr_codes_per_link = 1,  stats_history_days = 30  WHERE id IN ('root', 'def:org:0', 'def:usr:0');
UPDATE entitlement SET max_qr_codes_per_link = 1,  stats_history_days = 0   WHERE id IN ('anon', 'anonymous');
UPDATE entitlement SET max_qr_codes_per_link = 5,  stats_history_days = 365 WHERE id IN ('def:org:1', 'def:usr:1');
UPDATE entitlement SET max_qr_codes_per_link = 25, stats_history_days = 730 WHERE id IN ('def:org:2', 'def:usr:2');
UPDATE entitlement SET max_qr_codes_per_link = -1, stats_history_days = -1  WHERE id IN ('def:org:3', 'def:usr:3');

COMMIT;

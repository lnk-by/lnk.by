-- 0046_visitors: unique and returning visitors without storing IP addresses (docs/CLICK_EVENTS.md, "Visitors").
--
-- Each click gets an anonymous visitor code: a keyed hash of the IP address and the browser with a secret of
-- the link's organization. The secret is replaced every counting period (a day, week, month, 3 months or a
-- year, aligned to the calendar in UTC) and destroyed after it, so a code can be linked to a visitor only
-- while its period is open. The organization chooses the period (organization.visitor_period, NULL = the
-- platform default, a System setting), never longer than its plan allows (entitlement
-- max_visitor_period_days).
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0046_visitors.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE click_event ADD COLUMN IF NOT EXISTS visitor BIGINT; -- the anonymous visitor code; NULL = unknown (no IP, or recorded before 0046)

-- The organization's counting period: day | week | month | quarter | year; NULL = the platform default.
ALTER TABLE organization ADD COLUMN IF NOT EXISTS visitor_period VARCHAR(8)
	CHECK (visitor_period IN ('day', 'week', 'month', 'quarter', 'year'));

-- The secrets, one per organization and period (org_id NULL = links without an organization). The row is
-- kept after the period ends, with the secret wiped: the statistics need the period boundaries.
CREATE TABLE IF NOT EXISTS visitor_secret (
	id         UUID         PRIMARY KEY,
	org_id     UUID,                       -- no FK: the rows of a deleted organization are removed with it by the app
	period     VARCHAR(8)   NOT NULL,
	starts_at  TIMESTAMPTZ  NOT NULL,
	ends_at    TIMESTAMPTZ  NOT NULL,
	secret     BYTEA,                      -- encrypted with the application key (VISITOR_KEY); NULL once wiped
	created_at TIMESTAMPTZ  NOT NULL DEFAULT now()
);
-- at most one secret per organization starting at a moment (the race between two instances creating it)
CREATE UNIQUE INDEX IF NOT EXISTS idx_visitor_secret_start ON visitor_secret (COALESCE(org_id, '00000000-0000-0000-0000-000000000000'::UUID), starts_at);
CREATE INDEX IF NOT EXISTS idx_visitor_secret_live ON visitor_secret (ends_at) WHERE secret IS NOT NULL;

-- The plan's longest counting period, in days: 1 = a day, 7 = a week, 31 = a month, 92 = 3 months, 366 = a year.
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_visitor_period_days INT;  -- NULL = inherit
UPDATE entitlement SET max_visitor_period_days = 1   WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0') AND max_visitor_period_days IS NULL;
UPDATE entitlement SET max_visitor_period_days = 31  WHERE id IN ('def:org:1', 'def:usr:1') AND max_visitor_period_days IS NULL;
UPDATE entitlement SET max_visitor_period_days = 92  WHERE id IN ('def:org:2', 'def:usr:2') AND max_visitor_period_days IS NULL;
UPDATE entitlement SET max_visitor_period_days = 366 WHERE id IN ('def:org:3', 'def:usr:3') AND max_visitor_period_days IS NULL;

INSERT INTO feature_option (feature, value, label, sort) VALUES
	('max_visitor_period_days', '1', 'A day', 0), ('max_visitor_period_days', '7', 'A week', 1), ('max_visitor_period_days', '31', 'A month', 2),
	('max_visitor_period_days', '92', '3 months', 3), ('max_visitor_period_days', '366', 'A year', 4)
ON CONFLICT (feature, value) DO NOTHING;
INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('max_visitor_period_days', '1', 'USD', 0), ('max_visitor_period_days', '7', 'USD', 100), ('max_visitor_period_days', '31', 'USD', 200),
	('max_visitor_period_days', '92', 'USD', 300), ('max_visitor_period_days', '366', 'USD', 500)
ON CONFLICT (feature, value, currency) DO NOTHING;

COMMIT;

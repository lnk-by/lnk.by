-- 0068_conversions: conversion tracking (docs/CONVERSIONS.md) — leads and sales on the customer's site,
-- attributed back to the short-link click that brought the visitor.
--
-- 1. click_event.click_id: the id a click carries to the destination as lnk_cid=<base62> (shared/service/
--    clickid: seconds since 2025 in the high bits, random low bits). NULL for clicks without tracking and
--    for every click before this migration. A partial index finds a click by id; the id's embedded time
--    narrows the lookup to one or two monthly partitions.
-- 2. organization.conversion_tracking (the default for links that inherit, starts OFF), conversion_model
--    (last | first click) and conversion_window_days (1–365, default 90).
-- 3. shorturl.conversion_tracking: NULL = inherit the organization's default, true / false = per link.
--    Existing links inherit (the default is off, so nothing changes until an admin turns it on).
-- 4. entitlement.conversions_monthly: leads + sales + refunds an organization may record per calendar
--    month (UTC); 0 = not available, -1 = unlimited. Placeholders: Free 0, Starter 1,000, Pro 25,000,
--    Enterprise unlimited. Composable in "Build your own plan".
-- 5. conversion_event (one row per lead, sale or refund), conversion_customer (a customer's first and last
--    attributed click), conversion_usage (the monthly count), conversion_key (publishable browser keys).
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0068_conversions.sql
--
-- Safe to re-run. Creating the index on click_event locks each partition briefly (no CONCURRENTLY on a
-- partitioned table); the column is new and NULL everywhere, so the partial index is empty and quick.

BEGIN;

-- 1. click ids --------------------------------------------------------------------------------------------
ALTER TABLE click_event ADD COLUMN IF NOT EXISTS click_id BIGINT;
CREATE INDEX IF NOT EXISTS idx_click_event_click_id ON click_event (click_id) WHERE click_id IS NOT NULL;

-- 2. organization settings ------------------------------------------------------------------------------
ALTER TABLE organization ADD COLUMN IF NOT EXISTS conversion_tracking BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE organization ADD COLUMN IF NOT EXISTS conversion_model VARCHAR(5) NOT NULL DEFAULT 'last'
	CONSTRAINT organization_conversion_model_check CHECK (conversion_model IN ('last', 'first'));
ALTER TABLE organization ADD COLUMN IF NOT EXISTS conversion_window_days SMALLINT NOT NULL DEFAULT 90
	CONSTRAINT organization_conversion_window_check CHECK (conversion_window_days BETWEEN 1 AND 365);

-- 3. per-link setting -----------------------------------------------------------------------------------
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS conversion_tracking BOOLEAN;

-- 4. plans ----------------------------------------------------------------------------------------------
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS conversions_monthly INT;  -- NULL = inherit; 0 = none; -1 = unlimited
UPDATE entitlement SET conversions_monthly = 0     WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0') AND conversions_monthly IS NULL;
UPDATE entitlement SET conversions_monthly = 1000  WHERE id IN ('def:org:1', 'def:usr:1') AND conversions_monthly IS NULL;
UPDATE entitlement SET conversions_monthly = 25000 WHERE id IN ('def:org:2', 'def:usr:2') AND conversions_monthly IS NULL;
UPDATE entitlement SET conversions_monthly = -1    WHERE id IN ('def:org:3', 'def:usr:3') AND conversions_monthly IS NULL;

INSERT INTO feature_option (feature, value, label, sort) VALUES
	('conversions_monthly', '0', NULL, 0), ('conversions_monthly', '1000', NULL, 1), ('conversions_monthly', '10000', NULL, 2),
	('conversions_monthly', '100000', NULL, 3), ('conversions_monthly', '-1', 'Unlimited', 4)
ON CONFLICT (feature, value) DO NOTHING;
INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('conversions_monthly', '0', 'USD', 0), ('conversions_monthly', '1000', 'USD', 300), ('conversions_monthly', '10000', 'USD', 900),
	('conversions_monthly', '100000', 'USD', 2900), ('conversions_monthly', '-1', 'USD', 4900)
ON CONFLICT (feature, value, currency) DO NOTHING;

-- 5. conversions ----------------------------------------------------------------------------------------
-- One row per lead, sale or refund. Not partitioned: conversions are a small fraction of clicks, and the
-- per-organization dedupe key must be UNIQUE across all time (a partitioned table can only enforce
-- uniqueness that includes the partition key). The credited click's breakdown values are copied in, so
-- reports don't depend on click_event's retention.
CREATE TABLE IF NOT EXISTS conversion_event (
	id         UUID PRIMARY KEY,
	org_id     UUID        NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	type       VARCHAR(6)  NOT NULL CONSTRAINT conversion_event_type_check CHECK (type IN ('lead', 'sale', 'refund')),
	event_name VARCHAR(64) NOT NULL,
	ts         TIMESTAMPTZ NOT NULL,                 -- when it happened (the caller's timestamp, else receipt)
	-- the credited click; all NULL = not attributed (no click in the window). key loses its link when the
	-- link is deleted (the revenue stays, unattributed).
	key        VARCHAR(32) REFERENCES shorturl(key) ON DELETE SET NULL,
	click_id   BIGINT,
	click_ts   TIMESTAMPTZ,
	country    VARCHAR(8),
	device     VARCHAR(8),
	qr         VARCHAR(64),
	customer   BYTEA,                                -- SHA-256 of org id + the external customer id; never the id itself
	amount     BIGINT,                               -- minor units; sale >= 0, refund <= 0, lead NULL
	currency   CHAR(3),                              -- ISO 4217, upper case
	invoice_id VARCHAR(128),
	refund_of  UUID REFERENCES conversion_event(id) ON DELETE CASCADE,
	dedupe_key VARCHAR(200) NOT NULL,                -- sale:<invoice>, refund:<invoice>:<refund id>, lead:<event>:<customer|click>
	source     VARCHAR(7)  NOT NULL CONSTRAINT conversion_event_source_check CHECK (source IN ('server', 'browser')),
	verified   BOOLEAN     NOT NULL,                 -- server = true (API token), browser = false (publishable key)
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	CONSTRAINT conversion_event_dedupe UNIQUE (org_id, dedupe_key),
	CONSTRAINT conversion_event_amount_check CHECK (
		(type = 'lead' AND amount IS NULL AND currency IS NULL)
		OR (type = 'sale' AND amount >= 0 AND currency IS NOT NULL)
		OR (type = 'refund' AND amount <= 0 AND currency IS NOT NULL AND refund_of IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_conversion_event_org ON conversion_event (org_id, ts);
CREATE INDEX IF NOT EXISTS idx_conversion_event_key ON conversion_event (key, ts) WHERE key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_conversion_event_refund_of ON conversion_event (refund_of) WHERE refund_of IS NOT NULL;

-- A customer (per organization) and the clicks attributed to them: the first and the latest click a lead
-- or sale carried. A later sale without a click id is credited to one of them (the org's model).
CREATE TABLE IF NOT EXISTS conversion_customer (
	org_id         UUID        NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	customer       BYTEA       NOT NULL,
	first_click_id BIGINT      NOT NULL,
	first_click_ts TIMESTAMPTZ NOT NULL,
	first_key      VARCHAR(32) NOT NULL,
	last_click_id  BIGINT      NOT NULL,
	last_click_ts  TIMESTAMPTZ NOT NULL,
	last_key       VARCHAR(32) NOT NULL,
	lead_at        TIMESTAMPTZ,                      -- the first lead (time to lead = lead_at - first_click_ts)
	created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (org_id, customer)
);

-- Conversions recorded per organization and calendar month (UTC), against entitlement.conversions_monthly.
CREATE TABLE IF NOT EXISTS conversion_usage (
	organization_id UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	month           DATE NOT NULL,                   -- the first day of the month, UTC
	conversions     INT  NOT NULL DEFAULT 0 CHECK (conversions >= 0),
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (organization_id, month)
);

-- Publishable keys for the browser script (lnkby.js). Public by design (they sit in the page's HTML), so
-- stored as is; a key only works from its allowed origins and only records unverified conversions.
CREATE TABLE IF NOT EXISTS conversion_key (
	id              UUID PRIMARY KEY,
	org_id          UUID         NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	name            VARCHAR(128) NOT NULL DEFAULT '',
	key             VARCHAR(64)  NOT NULL UNIQUE,    -- lnkpk_ + 24 base-62 characters
	allowed_origins TEXT[]       NOT NULL DEFAULT '{}', -- scheme://host[:port], exact match
	created_by      UUID REFERENCES customer(id) ON DELETE SET NULL,
	created_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
	last_used_at    TIMESTAMPTZ,
	expires_at      TIMESTAMPTZ,                     -- set by a rotation: the old key keeps working until then
	revoked_at      TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_conversion_key_org ON conversion_key (org_id);

COMMIT;

-- 0067_city_geo: city-level click geolocation as a paid feature (docs/ANALYTICS.md, "Cities").
--
-- 1. click_event.region / click_event.city: the visitor's first-level subdivision and city (English names)
--    from the local GeoIP database (a City edition) or an edge header. NULL = unknown (a Country database,
--    GEO_CITY=off, or clicks from before this migration). Never coordinates. Added on the partitioned parent,
--    so every monthly partition gets them; no rewrite (nullable, no default).
--    No daily aggregate table: like country, every statistic reads click_event (docs/CLICK_EVENTS.md,
--    decision A; the rollup stays deferred until about 10M kept clicks).
-- 2. entitlement.city_stats: the plan switch that shows the Cities breakdown. Off on Free and Starter, on for
--    Pro and Enterprise (the plans with stats_level 3, the most detailed analytics). Only seed rows that have
--    no value yet are set, so a value a superadmin chose stays.
-- 3. Composable in "Build your own plan": false / true, $3 a month.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0067_city_geo.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE click_event ADD COLUMN IF NOT EXISTS region VARCHAR(64);  -- first-level subdivision (English); NULL = unknown
ALTER TABLE click_event ADD COLUMN IF NOT EXISTS city   VARCHAR(64);  -- city (English); NULL = unknown

ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS city_stats BOOLEAN;  -- NULL = inherit
UPDATE entitlement SET city_stats = false WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0', 'def:org:1', 'def:usr:1') AND city_stats IS NULL;
UPDATE entitlement SET city_stats = true  WHERE id IN ('def:org:2', 'def:usr:2', 'def:org:3', 'def:usr:3') AND city_stats IS NULL;

INSERT INTO feature_option (feature, value, label, sort) VALUES
	('city_stats', 'false', NULL, 0), ('city_stats', 'true', NULL, 1)
ON CONFLICT (feature, value) DO NOTHING;
INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('city_stats', 'false', 'USD', 0), ('city_stats', 'true', 'USD', 300)
ON CONFLICT (feature, value, currency) DO NOTHING;

COMMIT;

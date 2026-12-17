-- 0025_org_expected_country: a per-organization geo hint. ISO-3166 alpha-2 (e.g. 'IL', 'US'); empty
-- means "no hint". The stats geo step consults it only when a click's country can't be resolved from
-- an upstream geo header or MaxMind (mobile CGNAT, corporate egress) — a coarse fallback, never an
-- override.
--
--   psql "$DB_URL" -f shared/db/migrations/0025_org_expected_country.sql

BEGIN;

ALTER TABLE organization ADD COLUMN IF NOT EXISTS expected_country CHAR(2) NOT NULL DEFAULT '';

COMMIT;

-- Migration 0004 — landing-page config moves into the DB.
--
-- The editable page data (texts, colors, image URLs) is now the source of truth, stored
-- as JSONB on the page row instead of a JSON file in object storage. The served page is a
-- baked static HTML generated from this config. Idempotent; safe to re-run.
--
--   psql "$DB_URL" -f shared/db/migrations/0004_landingpage_config.sql

BEGIN;

ALTER TABLE landingpage ADD COLUMN IF NOT EXISTS config JSONB NOT NULL DEFAULT '{}';

COMMIT;
